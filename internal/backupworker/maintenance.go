package backupworker

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"time"
	"volume-backup-manager/internal/backupjob"
	"volume-backup-manager/internal/cinder"
	"volume-backup-manager/internal/jobmanager"
	"volume-backup-manager/internal/retention"
	"volume-backup-manager/internal/scheduler"
	"volume-backup-manager/internal/statestore"
)

type historyStore interface {
	ListJobs(context.Context, string) ([]statestore.JobRecord, error)
}
type notificationStore interface {
	historyStore
	SetNotification(context.Context, string, string, string, uint64) error
}
type deletingAPI interface {
	DeleteBackup(context.Context, string) error
}

// 알림 또는 보존 처리 실패 때문에 진행 중인 백업·서비스 재개를 건너뛰지 않습니다.
func (w *Worker) Tick(ctx context.Context) error {
	backupErr := w.tickBackup(ctx)
	if backupErr != nil {
		return errors.Join(backupErr, w.notify(ctx))
	}
	return errors.Join(w.schedule(ctx), w.prune(ctx), w.notify(ctx))
}

func (w *Worker) schedule(ctx context.Context) error {
	if w.ScheduleSince.IsZero() {
		return nil
	}
	history, ok := w.Store.(historyStore)
	if !ok {
		return fmt.Errorf("예약 이력 조회 연결이 없습니다")
	}
	pending, err := w.Store.ListUnresolvedJobs(ctx)
	if err != nil {
		return err
	}
	busy := map[string]bool{}
	for _, r := range pending {
		busy[r.Job.Target] = true
	}
	now := time.Now()
	if w.ScheduleSince.After(now) {
		return nil
	}
	for name, t := range w.Targets {
		if !t.Automatic || busy[name] {
			continue
		}
		rows, err := history.ListJobs(ctx, name)
		if err != nil {
			return err
		}
		checked := w.ScheduleSince
		for _, row := range rows {
			if row.Job.ScheduledAtUnix > checked.Unix() {
				checked = time.Unix(row.Job.ScheduledAtUnix, 0)
			}
		}
		slot, err := scheduler.Due(t, checked, now)
		if err != nil {
			return err
		}
		if slot == nil {
			continue
		}
		// MySQL 실행부 연결 전에는 증분 예약을 생성하지 않습니다.
		if slot.Kind != "full" {
			return fmt.Errorf("현재 운영 실행부는 전체 백업만 지원합니다")
		}
		digest := sha256.Sum256([]byte(slot.Key()))
		id := fmt.Sprintf("scheduled-%x", digest[:16])
		if err = w.Authority.Validate(ctx, w.Grant); err != nil {
			return err
		}
		job := backupjob.Job{ID: id, Target: name, SlotKey: "manual-" + id, ConfigVersion: t.Version, State: backupjob.Queued, Manual: true, CinderVolumeID: t.VolumeID, CreatedAtUnix: now.Unix(), ScheduledAtUnix: slot.At.Unix()}
		if err = w.Manager.Create(ctx, job); err != nil {
			return err
		}
	}
	return nil
}

func (w *Worker) notify(ctx context.Context) error {
	if w.Notifier == nil {
		return nil
	}
	store, ok := w.Store.(notificationStore)
	if !ok {
		return fmt.Errorf("알림 이력 저장소가 없습니다")
	}
	for name := range w.Targets {
		jobs, err := store.ListJobs(ctx, name)
		if err != nil {
			return err
		}
		backups, err := w.Store.ListBackups(ctx, name)
		if err != nil {
			return err
		}
		cleanupIssue := map[string]bool{}
		for _, b := range backups {
			if b.Backup.SnapshotCleanup == "error" || b.Backup.PruneState == "error" {
				cleanupIssue[b.Backup.JobID] = true
			}
		}
		for _, row := range jobs {
			j := row.Job
			if j.CreatedAtUnix == 0 || !j.Manual {
				continue
			}
			kind := ""
			switch {
			case j.State == backupjob.Complete:
				kind = "success"
			case j.State == backupjob.Failed:
				kind = "failure"
			case j.Hold || j.State == backupjob.NeedsCheck || j.State == backupjob.RecoveryNeeded:
				kind = "attention"
			case j.State != backupjob.Queued:
				kind = "start"
			}
			kinds := []string{}
			if kind != "" {
				kinds = append(kinds, kind)
			}
			if cleanupIssue[j.ID] {
				kinds = append(kinds, "cleanup")
			}
			for _, k := range kinds {
				current, err := w.Store.GetJob(ctx, j.ID)
				if err != nil {
					return err
				}
				state := current.Job.Notifications[k]
				if state == "sending" {
					if err = store.SetNotification(ctx, j.ID, k, "unknown", current.Revision); err != nil {
						return err
					}
					continue
				}
				if state != "" {
					continue
				}
				if err = store.SetNotification(ctx, j.ID, k, "sending", current.Revision); err != nil {
					return err
				}
				if err = w.Authority.Validate(ctx, w.Grant); err != nil {
					return err
				}
				labels := map[string]string{"start": "백업 시작", "success": "백업 완료(메타데이터 검증)", "failure": "백업 실패", "attention": "백업 확인 필요", "cleanup": "백업 정리 확인 필요"}
				sendErr := w.Notifier.Send(ctx, fmt.Sprintf("[%s] 대상=%s 작업=%s 상태=%s 백업=%s 서비스재개필요=%t", labels[k], name, j.ID, j.State, j.BackupID, j.ResumeRequired))
				updated, err := w.Store.GetJob(ctx, j.ID)
				if err != nil {
					return err
				}
				result := "sent"
				if sendErr != nil {
					result = "unknown"
				}
				if err = store.SetNotification(ctx, j.ID, k, result, updated.Revision); err != nil {
					return err
				}
				if sendErr != nil {
					return sendErr
				}
			}
		}
	}
	return nil
}

func (w *Worker) prune(ctx context.Context) error {
	if !w.RetentionEnabled || time.Now().Before(w.nextPrune) {
		return nil
	}
	w.nextPrune = time.Now().Add(time.Minute)
	api, ok := w.API.(deletingAPI)
	if !ok {
		return fmt.Errorf("백업 보존 정리 연결이 없습니다")
	}
	pending, err := w.Store.ListUnresolvedJobs(ctx)
	if err != nil {
		return err
	}
	busy := map[string]bool{}
	for _, r := range pending {
		busy[r.Job.Target] = true
	}
	for name, t := range w.Targets {
		if busy[name] {
			continue
		}
		rows, err := w.Store.ListBackups(ctx, name)
		if err != nil {
			return err
		}
		scope := name + "/" + t.VolumeID + "/" + t.Preparation
		records := []retention.Backup{}
		selected := map[string]statestore.StoredBackup{}
		latest := ""
		var newest time.Time
		for _, row := range rows {
			b := row.Backup
			if b.VolumeID != t.VolumeID || b.PruneState == "deleted" {
				continue
			}
			job, err := w.Store.GetJob(ctx, b.JobID)
			if err != nil {
				return err
			}
			original, err := w.Store.GetTarget(ctx, name, job.Job.ConfigVersion)
			if err != nil {
				return err
			}
			if original.VolumeID != t.VolumeID || original.Preparation != t.Preparation {
				continue
			}
			if job.Job.State != backupjob.Complete || job.Job.ResumeRequired || job.Job.BackupID != b.ID || b.Incremental == nil {
				continue
			}
			parent := ""
			if *b.Incremental {
				if b.ParentID == nil || *b.ParentID == "" {
					return fmt.Errorf("증분 백업 부모 정보가 없어 정리를 보류합니다")
				}
				parent = *b.ParentID
			} else if b.ParentID != nil && *b.ParentID != "" {
				return fmt.Errorf("전체 백업 부모 정보 모순")
			}
			verified := b.State == "available" && (b.Verification == jobmanager.MetadataVerified || b.Verification == statestore.RestoreVerificationPassed)
			if w.RetentionVerification != "metadata" {
				verified = verified && b.RestoreVerified && b.Verification == statestore.RestoreVerificationPassed
			}
			records = append(records, retention.Backup{ID: b.ID, Scope: scope, Parent: parent, Created: b.DataTime, Verified: verified, Hold: !verified})
			selected[b.ID] = row
			if verified && (latest == "" || b.DataTime.After(newest) || (b.DataTime.Equal(newest) && b.ID > latest)) {
				latest = b.ID
				newest = b.DataTime
			}
		}
		if latest == "" {
			continue
		}
		anchor, err := w.API.GetBackup(ctx, latest)
		if err != nil {
			return err
		}
		if anchor.ID != latest || anchor.VolumeID != t.VolumeID || anchor.Status != "available" {
			return fmt.Errorf("보호할 최신 정상 백업의 현재 상태 확인 필요")
		}
		plan, err := retention.Build(scope, records, t.Retention, latest, time.Now())
		if err != nil {
			return err
		}
		for _, id := range plan.Candidates {
			row := selected[id]
			b := row.Backup
			live, err := w.API.GetBackup(ctx, id)
			var missing *cinder.APIError
			if errors.As(err, &missing) && missing.StatusCode == 404 {
				b.PruneState = "deleted"
				if err = w.Store.SaveBackup(ctx, b, row.Revision); err != nil {
					return err
				}
				continue
			}
			if err != nil {
				return err
			}
			if live.Status == "deleting" {
				continue
			}
			if live.ID != b.ID || live.VolumeID != b.VolumeID || live.Status != "available" || live.IsIncremental == nil || *live.IsIncremental != *b.Incremental || live.HasDependentBackups == nil || *live.HasDependentBackups {
				return fmt.Errorf("삭제 대상의 현재 상태 또는 증분 의존 관계 확인 필요")
			}
			if b.PruneState != "requested" {
				b.PruneState = "requested"
				if err = w.Store.SaveBackup(ctx, b, row.Revision); err != nil {
					return err
				}
				row.Revision++
			}
			if err = w.Authority.Validate(ctx, w.Grant); err != nil {
				return err
			}
			if err = api.DeleteBackup(ctx, id); err != nil {
				b.PruneState = "error"
				if saveErr := w.Store.SaveBackup(ctx, b, row.Revision); saveErr != nil {
					return saveErr
				}
				return err
			}
			// 자식 삭제 완료를 확인한 뒤 다음 회차에 부모를 판단합니다.
			return nil
		}
	}
	return nil
}
