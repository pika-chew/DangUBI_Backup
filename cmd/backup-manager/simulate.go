package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"time"
	"volume-backup-manager/internal/backupjob"
	"volume-backup-manager/internal/cinder"
	"volume-backup-manager/internal/config"
	"volume-backup-manager/internal/jobmanager"
	"volume-backup-manager/internal/leadership"
	"volume-backup-manager/internal/retention"
	"volume-backup-manager/internal/statestore"
)

// 모의 실행 전용 객체입니다. 실제 접속 설정·드라이버·외부 제어부를 생성하지 않습니다.
type simulationStore struct {
	jobs    map[string]statestore.JobRecord
	backups []statestore.StoredBackup
	target  config.Target
}

func (s *simulationStore) CreateJob(_ context.Context, j backupjob.Job) error {
	for _, r := range s.jobs {
		if r.Job.ID == j.ID || r.Job.SlotKey == j.SlotKey || (r.Job.Target == j.Target && r.Job.State != backupjob.Complete && r.Job.State != backupjob.Failed) {
			return statestore.ErrConflict
		}
	}
	s.jobs[j.ID] = statestore.JobRecord{Job: j, Revision: 1}
	return nil
}
func (s *simulationStore) SaveJob(_ context.Context, j backupjob.Job, rev uint64) error {
	r, ok := s.jobs[j.ID]
	if !ok || r.Revision != rev {
		return statestore.ErrConflict
	}
	s.jobs[j.ID] = statestore.JobRecord{Job: j, Revision: rev + 1}
	return nil
}
func (s *simulationStore) GetJob(_ context.Context, id string) (statestore.JobRecord, error) {
	r, ok := s.jobs[id]
	if !ok {
		return r, statestore.ErrNotFound
	}
	return r, nil
}
func (s *simulationStore) ListJobs(_ context.Context, target string) ([]statestore.JobRecord, error) {
	var rows []statestore.JobRecord
	for _, r := range s.jobs {
		if r.Job.Target == target {
			rows = append(rows, r)
		}
	}
	return rows, nil
}
func (s *simulationStore) ListUnresolvedJobs(context.Context) ([]statestore.JobRecord, error) {
	var rows []statestore.JobRecord
	for _, r := range s.jobs {
		if r.Job.State != backupjob.Complete && r.Job.State != backupjob.Failed {
			rows = append(rows, r)
		}
	}
	return rows, nil
}
func (s *simulationStore) SaveBackup(_ context.Context, b statestore.BackupRecord, rev uint64) error {
	if rev != 0 {
		return statestore.ErrConflict
	}
	for _, r := range s.backups {
		if r.Backup.ID == b.ID {
			return statestore.ErrConflict
		}
	}
	s.backups = append(s.backups, statestore.StoredBackup{Backup: b, Revision: 1})
	return nil
}
func (s *simulationStore) ListBackups(context.Context, string) ([]statestore.StoredBackup, error) {
	return s.backups, nil
}
func (s *simulationStore) GetTarget(context.Context, string, int) (config.Target, error) {
	return s.target, nil
}

type simulationAuthority struct{ grant leadership.Grant }

func (a *simulationAuthority) Acquire(context.Context) (leadership.Grant, error) { return a.grant, nil }
func (a *simulationAuthority) Validate(_ context.Context, g leadership.Grant) error {
	if g != a.grant {
		return leadership.ErrNotLeader
	}
	return nil
}
func (a *simulationAuthority) Release(context.Context, leadership.Grant) error {
	a.grant = leadership.Grant{}
	return nil
}

type simulationService struct{ calls []string }

func (s *simulationService) PrepareControl(context.Context, string) error {
	s.calls = append(s.calls, "제어준비")
	return nil
}
func (s *simulationService) Stop(context.Context, string) error {
	s.calls = append(s.calls, "중지")
	return nil
}
func (s *simulationService) Flush(context.Context, string) error {
	s.calls = append(s.calls, "쓰기반영")
	return nil
}
func (s *simulationService) Resume(context.Context, string) error {
	s.calls = append(s.calls, "재개")
	return nil
}
func (s *simulationService) Healthy(context.Context, string) error {
	s.calls = append(s.calls, "정상확인")
	return nil
}
func (s *simulationService) CompleteControl(context.Context, string) error {
	s.calls = append(s.calls, "재개기록완료")
	return nil
}

type simulationCinder struct {
	snapshots, backups int
	ambiguous          bool
}

func (c *simulationCinder) CreateSnapshot(context.Context, string, string) (string, error) {
	c.snapshots++
	return "s1", nil
}
func (c *simulationCinder) CreateBackup(context.Context, string, string, bool, string) (string, error) {
	c.backups++
	if c.ambiguous {
		return "", &cinder.CreateError{Uncertain: true}
	}
	return "b1", nil
}
func (c *simulationCinder) GetVolume(context.Context, string) (cinder.Volume, error) {
	return cinder.Volume{ID: "v1", Status: "in-use", Size: 30}, nil
}
func (c *simulationCinder) GetSnapshot(context.Context, string) (cinder.Snapshot, error) {
	return cinder.Snapshot{ID: "s1", VolumeID: "v1", Status: "available", CreatedAt: "2026-11-15T01:00:00Z"}, nil
}
func (c *simulationCinder) GetBackup(context.Context, string) (cinder.Backup, error) {
	sid := "s1"
	inc := false
	parent := ""
	return cinder.Backup{ID: "b1", VolumeID: "v1", SnapshotID: &sid, IsIncremental: &inc, ParentID: &parent, Status: "available", DataTimestamp: "2026-11-15T01:00:00Z"}, nil
}
func (c *simulationCinder) ListBackups(ctx context.Context, _ string) ([]cinder.Backup, error) {
	b, e := c.GetBackup(ctx, "b1")
	return []cinder.Backup{b}, e
}
func (c *simulationCinder) SnapshotStatus(context.Context, string) (string, error) {
	return "available", nil
}
func (c *simulationCinder) BackupStatus(context.Context, string) (string, error) {
	return "available", nil
}

type simulationResult struct {
	Scenario         string            `json:"사례"`
	States           []backupjob.State `json:"단계"`
	SnapshotRequests int               `json:"스냅샷_생성_요청수"`
	BackupRequests   int               `json:"백업_생성_요청수"`
	HistoryCount     int               `json:"백업_이력수"`
	ServiceCalls     []string          `json:"모의_서비스_제어"`
	NextBlocked      bool              `json:"다음_작업_차단"`
	Protected        []string          `json:"보호_백업"`
	Candidates       []string          `json:"정리_후보"`
	Reasons          []string          `json:"정리_보류_이유"`
}

func simulationScenario(ctx context.Context, name string) (simulationResult, error) {
	result := simulationResult{Scenario: name, Protected: []string{}, Candidates: []string{}, Reasons: []string{}}
	t := config.Defaults()[0]
	t.VolumeID = "v1"
	store := &simulationStore{jobs: map[string]statestore.JobRecord{}, target: t}
	authority := &simulationAuthority{grant: leadership.Grant{Owner: "simulation-1", Generation: 1}}
	service := &simulationService{}
	api := &simulationCinder{ambiguous: name == "백업 응답 단절"}
	manager, err := jobmanager.New(ctx, authority, authority.grant, store)
	if err != nil {
		return result, err
	}
	j := backupjob.Job{ID: "simulation-job", Target: t.Name, SlotKey: "simulation-slot", ConfigVersion: 1, State: backupjob.Queued}
	if err := manager.Create(ctx, j); err != nil {
		return result, err
	}
	record := func() { result.States = append(result.States, store.jobs[j.ID].Job.State) }
	record()
	q := jobmanager.CinderRequest{VolumeID: "v1"}
	steps := []func() error{
		func() error { return manager.Advance(ctx, j.ID, "시작") },
		func() error { return manager.ProcessService(ctx, j.ID, service) },
		func() error { return manager.ProcessCinder(ctx, j.ID, api, q) },
		func() error { return manager.ProcessCinder(ctx, j.ID, api, q) },
		func() error { return manager.ProcessService(ctx, j.ID, service) },
	}
	for _, step := range steps {
		if err := step(); err != nil {
			return result, err
		}
		record()
	}
	err = manager.ProcessCinder(ctx, j.ID, api, q)
	record()
	if name == "백업 응답 단절" {
		if err == nil {
			return result, fmt.Errorf("응답 단절이 차단되지 않았습니다")
		}
	} else if err != nil {
		return result, err
	}
	if name != "정상" {
		old := manager
		authority.grant = leadership.Grant{Owner: "simulation-2", Generation: 2}
		if e := old.ProcessCinder(ctx, j.ID, api, q); e == nil {
			return result, fmt.Errorf("이전 관리기 권한이 차단되지 않았습니다")
		}
		manager, err = jobmanager.New(ctx, authority, authority.grant, store)
		if err != nil {
			return result, err
		}
		if _, err = manager.InspectCinder(ctx, j.ID, api, true); err != nil {
			return result, err
		}
		record()
	}
	if name == "백업 응답 단절" {
		if e := manager.ProcessCinder(ctx, j.ID, api, q); e == nil {
			return result, fmt.Errorf("미해결 요청의 재생성이 차단되지 않았습니다")
		}
		next := j
		next.ID = "next-job"
		next.SlotKey = "next-slot"
		result.NextBlocked = manager.Create(ctx, next) != nil
		if !result.NextBlocked {
			return result, fmt.Errorf("다음 작업이 차단되지 않았습니다")
		}
	} else {
		if name == "정상" {
			if err := manager.ProcessCinder(ctx, j.ID, api, q); err != nil {
				return result, err
			}
			record()
		}
		if err := manager.VerifyCinderMetadata(ctx, j.ID, api); err != nil {
			return result, err
		}
		record()
	}
	review, err := retention.FromHistory(ctx, store, t.Name, t.Version, time.Date(2026, 11, 15, 2, 0, 0, 0, time.UTC))
	if err != nil {
		return result, err
	}
	result.Protected = review.Protected
	result.Candidates = review.Candidates
	result.Reasons = review.Blocked
	result.SnapshotRequests = api.snapshots
	result.BackupRequests = api.backups
	result.HistoryCount = len(store.backups)
	result.ServiceCalls = service.calls
	if api.snapshots != 1 || api.backups != 1 || review.DeleteEnabled {
		return result, fmt.Errorf("생성 횟수 또는 삭제 제한 검증에 실패했습니다")
	}
	return result, nil
}

func simulate(out io.Writer) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	results := []simulationResult{}
	for _, name := range []string{"정상", "백업 응답 단절", "백업 생성 후 인계"} {
		r, e := simulationScenario(ctx, name)
		if e != nil {
			return e
		}
		results = append(results, r)
	}
	payload := struct {
		Scope   string             `json:"실행_범위"`
		Results []simulationResult `json:"결과"`
	}{"메모리 모의 실행: 실제 서비스·Cinder·Swift·DB·etcd 접속 없음", results}
	encoder := json.NewEncoder(out)
	encoder.SetIndent("", "  ")
	return encoder.Encode(payload)
}
