package retention

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"time"
	"volume-backup-manager/internal/backupjob"
	"volume-backup-manager/internal/config"
	"volume-backup-manager/internal/statestore"
)

// HistorySource는 읽기만 노출합니다. 후보 계산에는 실행 권한이나 삭제 API가 없습니다.
type HistorySource interface {
	GetTarget(context.Context, string, int) (config.Target, error)
	GetJob(context.Context, string) (statestore.JobRecord, error)
	ListJobs(context.Context, string) ([]statestore.JobRecord, error)
	ListBackups(context.Context, string) ([]statestore.StoredBackup, error)
}
type Review struct {
	Scope         string
	Protected     []string
	Candidates    []string
	Blocked       []string
	DeleteEnabled bool
}

// FromHistory는 고정된 설정 버전의 계획만 계산합니다. 모든 결과는 삭제 실행 허가가 아닙니다.
func FromHistory(ctx context.Context, source HistorySource, target string, version int, now time.Time) (Review, error) {
	result := Review{Protected: []string{}, Candidates: []string{}, Blocked: []string{}}
	if source == nil || now.IsZero() {
		return result, fmt.Errorf("이력 조회부와 기준 시각이 필요합니다")
	}
	t, err := source.GetTarget(ctx, target, version)
	if err != nil {
		return result, err
	}
	if t.Name != target || t.Version != version || t.VolumeID == "" {
		return result, fmt.Errorf("대상 설정 버전과 원본 볼륨을 확인해야 합니다")
	}
	if err := t.Validate(); err != nil {
		return result, err
	}
	scope, _ := json.Marshal([]any{target, t.VolumeID, version})
	result.Scope = string(scope)
	rows, err := source.ListBackups(ctx, target)
	if err != nil {
		return result, err
	}
	jobs, err := source.ListJobs(ctx, target)
	if err != nil {
		return result, err
	}
	for _, r := range jobs {
		if r.Job.Target != target {
			return Review{}, fmt.Errorf("작업 이력 대상이 일치하지 않습니다")
		}
		if r.Job.State != backupjob.Complete && r.Job.State != backupjob.Failed {
			result.Blocked = append(result.Blocked, "진행·미해결 작업이 있어 정리 후보 계산을 보류합니다")
			break
		}
	}
	seen := map[string]bool{}
	var records []Backup
	latest := ""
	var latestTime time.Time
	for _, row := range rows {
		b := row.Backup
		if b.ID == "" || b.Target != target || seen[b.ID] || row.Revision < 1 {
			return Review{}, fmt.Errorf("백업 이력 대상·식별자·버전이 올바르지 않습니다")
		}
		seen[b.ID] = true
		result.Protected = append(result.Protected, b.ID)
		if b.VolumeID != t.VolumeID {
			continue
		}
		job, e := source.GetJob(ctx, b.JobID)
		if e != nil {
			return Review{}, e
		}
		if job.Job.ID != b.JobID || job.Job.Target != target {
			return Review{}, fmt.Errorf("백업 원본 작업이 일치하지 않습니다")
		}
		if job.Job.ConfigVersion != version {
			continue
		}
		if job.Job.BackupID != b.ID || job.Job.CinderVolumeID != b.VolumeID || job.Job.SnapshotID != b.SnapshotID || job.Job.ResumeRequired || job.Job.State != backupjob.Complete {
			result.Blocked = append(result.Blocked, b.ID+": 완료된 원본 작업을 확인해야 합니다")
			continue
		}
		if b.Incremental == nil || b.ParentID == nil {
			result.Blocked = append(result.Blocked, b.ID+": 백업 방식 또는 부모 정보가 미제공입니다")
			continue
		}
		if (*b.Incremental && *b.ParentID == "") || (!*b.Incremental && *b.ParentID != "") {
			result.Blocked = append(result.Blocked, b.ID+": 전체·증분과 부모 정보가 모순됩니다")
			continue
		}
		verified := b.RestoreVerified && b.Verification == statestore.RestoreVerificationPassed && b.State == "available"
		records = append(records, Backup{ID: b.ID, Scope: result.Scope, Parent: *b.ParentID, Created: b.DataTime, Verified: verified, Hold: !verified})
		if verified && (latest == "" || b.DataTime.After(latestTime) || (b.DataTime.Equal(latestTime) && b.ID > latest)) {
			latest = b.ID
			latestTime = b.DataTime
		}
	}
	sort.Strings(result.Protected)
	if len(result.Blocked) > 0 {
		return result, nil
	}
	if len(records) == 0 {
		result.Blocked = append(result.Blocked, "해당 보호 범위의 백업 이력이 없습니다")
		return result, nil
	}
	if latest == "" {
		result.Blocked = append(result.Blocked, "복구 검증된 정상 백업이 없어 모든 이력을 보호합니다")
		return result, nil
	}
	plan, err := Build(result.Scope, records, t.Retention, latest, now)
	if err != nil {
		result.Blocked = append(result.Blocked, err.Error())
		return result, nil
	}
	candidate := map[string]bool{}
	for _, id := range plan.Candidates {
		candidate[id] = true
	}
	protected := []string{}
	for _, id := range result.Protected {
		if !candidate[id] {
			protected = append(protected, id)
		}
	}
	result.Protected = protected
	result.Candidates = append(result.Candidates, plan.Candidates...)
	return result, nil
}
