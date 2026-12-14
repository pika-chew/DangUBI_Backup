// Package jobmanager은 실행 권한·저장소·장애 인계의 연결을 담당합니다.
package jobmanager

import (
	"context"
	"fmt"
	"sort"
	"sync"
	"volume-backup-manager/internal/backupjob"
	"volume-backup-manager/internal/leadership"
	"volume-backup-manager/internal/statestore"
)

type JobStore interface {
	CreateJob(context.Context, backupjob.Job) error
	SaveJob(context.Context, backupjob.Job, uint64) error
	GetJob(context.Context, string) (statestore.JobRecord, error)
	ListUnresolvedJobs(context.Context) ([]statestore.JobRecord, error)
}
type Manager struct {
	mu        sync.Mutex
	authority leadership.Authority
	grant     leadership.Grant
	store     JobStore
	pending   map[string]statestore.JobRecord
	checked   map[string]bool
}

// New는 SQLStore.WithAuthority로 활성화한 저장소를 전달받아 미해결 작업 전체를 수집합니다.
func New(ctx context.Context, a leadership.Authority, g leadership.Grant, store JobStore) (*Manager, error) {
	if a == nil || store == nil || g.Owner == "" || g.Generation <= 0 {
		return nil, leadership.ErrNotLeader
	}
	if err := a.Validate(ctx, g); err != nil {
		return nil, err
	}
	rows, err := store.ListUnresolvedJobs(ctx)
	if err != nil {
		return nil, err
	}
	m := &Manager{authority: a, grant: g, store: store, pending: map[string]statestore.JobRecord{}, checked: map[string]bool{}}
	for _, r := range rows {
		if r.Job.ID == "" || r.Job.Target == "" || r.Revision < 1 || r.Job.State == backupjob.Complete || r.Job.State == backupjob.Failed {
			return nil, fmt.Errorf("인계 작업 정보가 올바르지 않습니다")
		}
		if _, ok := m.pending[r.Job.ID]; ok {
			return nil, fmt.Errorf("인계 작업 식별자가 중복됐습니다")
		}
		m.pending[r.Job.ID] = r
	}
	if err := a.Validate(ctx, g); err != nil {
		return nil, err
	}
	return m, nil
}

type Pending struct {
	JobID    string
	Target   string
	Revision uint64
	Action   string
}

func (m *Manager) Pending() []Pending {
	m.mu.Lock()
	defer m.mu.Unlock()
	result := []Pending{}
	for _, r := range m.pending {
		result = append(result, Pending{JobID: r.Job.ID, Target: r.Job.Target, Revision: r.Revision, Action: backupjob.Takeover(r.Job)})
	}
	sort.Slice(result, func(i, j int) bool { return result[i].JobID < result[j].JobID })
	return result
}
func (m *Manager) Create(ctx context.Context, j backupjob.Job) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.authority.Validate(ctx, m.grant); err != nil {
		return err
	}
	for _, r := range m.pending {
		if r.Job.Target == j.Target {
			return fmt.Errorf("해당 대상의 인계·진행 작업을 먼저 해결해야 합니다")
		}
	}
	if err := m.store.CreateJob(ctx, j); err != nil {
		return err
	}
	r, err := m.store.GetJob(ctx, j.ID)
	if err != nil {
		return err
	}
	m.pending[j.ID] = r
	m.checked[j.ID] = true
	return nil
}
func (m *Manager) Advance(ctx context.Context, id, event string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.authority.Validate(ctx, m.grant); err != nil {
		return err
	}
	r, err := m.store.GetJob(ctx, id)
	if err != nil {
		return err
	}
	if _, ok := m.pending[id]; !ok {
		return fmt.Errorf("이 관리기의 인계·진행 목록에 없는 작업입니다")
	}
	if !m.checked[id] {
		return fmt.Errorf("인계 작업은 실제 자원 대조를 먼저 수행해야 합니다")
	}
	next, err := backupjob.AuthorizedStep(ctx, m.authority, m.grant, r.Job, event)
	if err != nil {
		return err
	}
	if err := m.store.SaveJob(ctx, next, r.Revision); err != nil {
		return err
	}
	r.Job = next
	r.Revision++
	if next.State == backupjob.Complete || next.State == backupjob.Failed {
		delete(m.pending, id)
		delete(m.checked, id)
	} else {
		m.pending[id] = r
	}
	return nil
}

type Observation struct {
	Revision               uint64
	Outcome                string
	ServiceReady           bool
	NoOutstandingOperation bool
	Verified               bool
	BackupID               string
	SnapshotID             string
}

// Reconcile는 호출자가 실제 자원 대조로 확인한 관측 결과만 반영합니다. 자체 API 조회는 없습니다.
func (m *Manager) Reconcile(ctx context.Context, id string, o Observation) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.authority.Validate(ctx, m.grant); err != nil {
		return err
	}
	if _, ok := m.pending[id]; !ok {
		return fmt.Errorf("인계·진행 목록에 없는 작업입니다")
	}
	r, err := m.store.GetJob(ctx, id)
	if err != nil {
		return err
	}
	if r.Revision != o.Revision {
		return statestore.ErrConflict
	}
	j := r.Job
	if (j.BackupID != "" && o.BackupID != "" && j.BackupID != o.BackupID) || (j.SnapshotID != "" && o.SnapshotID != "" && j.SnapshotID != o.SnapshotID) {
		return fmt.Errorf("기존 자원 식별자를 다른 자원으로 바꿀 수 없습니다")
	}
	if o.BackupID != "" {
		j.BackupID = o.BackupID
	}
	if o.SnapshotID != "" {
		j.SnapshotID = o.SnapshotID
	}
	switch o.Outcome {
	case "진행중":
		if !o.ServiceReady || j.BackupID == "" {
			return fmt.Errorf("서비스 재개와 기존 백업 ID 확인이 필요합니다")
		}
		j.State = backupjob.BackingUp
		j.ResumeRequired = false
		j.FailurePending = false
	case "검증완료":
		if !o.ServiceReady || !o.NoOutstandingOperation || !o.Verified || j.BackupID == "" {
			return fmt.Errorf("서비스·실제 종료·검증 결과 확인이 필요합니다")
		}
		j.State = backupjob.Complete
		j.ResumeRequired = false
		j.FailurePending = false
	case "실패확정":
		if !o.ServiceReady || !o.NoOutstandingOperation {
			return fmt.Errorf("서비스 정상 상태와 남은 외부 작업 없음의 확인이 필요합니다")
		}
		j.State = backupjob.Failed
		j.ResumeRequired = false
	case "재개필요":
		j.State = backupjob.RecoveryNeeded
		j.ResumeRequired = true
	case "접수불명":
		j.State = backupjob.NeedsCheck
		if o.ServiceReady {
			j.ResumeRequired = false
		}
	default:
		return fmt.Errorf("지원하지 않는 대조 결과입니다")
	}
	if err := m.store.SaveJob(ctx, j, r.Revision); err != nil {
		return err
	}
	if j.State == backupjob.Complete || j.State == backupjob.Failed {
		delete(m.pending, id)
		delete(m.checked, id)
	} else {
		m.pending[id] = statestore.JobRecord{Job: j, Revision: r.Revision + 1}
		m.checked[id] = o.Outcome == "진행중"
	}
	return nil
}
