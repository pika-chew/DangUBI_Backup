package jobmanager

import (
	"context"
	"fmt"
	"testing"
	"volume-backup-manager/internal/backupjob"
	"volume-backup-manager/internal/leadership"
	"volume-backup-manager/internal/statestore"
)

type mockAuthority struct{ valid bool }

func (a *mockAuthority) Acquire(context.Context) (leadership.Grant, error) {
	return leadership.Grant{}, nil
}
func (a *mockAuthority) Release(context.Context, leadership.Grant) error { return nil }
func (a *mockAuthority) Validate(context.Context, leadership.Grant) error {
	if !a.valid {
		return leadership.ErrNotLeader
	}
	return nil
}

type mockStore struct {
	records map[string]statestore.JobRecord
	scanErr error
	saveErr error
	creates int
}

func (s *mockStore) ListUnresolvedJobs(context.Context) ([]statestore.JobRecord, error) {
	if s.scanErr != nil {
		return nil, s.scanErr
	}
	var rows []statestore.JobRecord
	for _, r := range s.records {
		if r.Job.State != backupjob.Complete && r.Job.State != backupjob.Failed {
			rows = append(rows, r)
		}
	}
	return rows, nil
}
func (s *mockStore) CreateJob(ctx context.Context, j backupjob.Job) error {
	for _, r := range s.records {
		if r.Job.ID == j.ID || r.Job.SlotKey == j.SlotKey || (r.Job.Target == j.Target && r.Job.State != backupjob.Complete && r.Job.State != backupjob.Failed) {
			return statestore.ErrConflict
		}
	}
	s.creates++
	s.records[j.ID] = statestore.JobRecord{Job: j, Revision: 1}
	return nil
}
func (s *mockStore) GetJob(ctx context.Context, id string) (statestore.JobRecord, error) {
	r, ok := s.records[id]
	if !ok {
		return r, statestore.ErrNotFound
	}
	return r, nil
}
func (s *mockStore) SaveJob(ctx context.Context, j backupjob.Job, rev uint64) error {
	if s.saveErr != nil {
		return s.saveErr
	}
	r := s.records[j.ID]
	if r.Revision != rev {
		return statestore.ErrConflict
	}
	r.Job = j
	r.Revision++
	s.records[j.ID] = r
	return nil
}
func pendingJob() backupjob.Job {
	return backupjob.Job{ID: "old", Target: "jenkins", SlotKey: "old-slot", ConfigVersion: 1, State: backupjob.NeedsCheck, ResumeRequired: true}
}
func setup(t *testing.T) (*Manager, *mockStore, *mockAuthority) {
	t.Helper()
	s := &mockStore{records: map[string]statestore.JobRecord{"old": {Job: pendingJob(), Revision: 3}}}
	a := &mockAuthority{valid: true}
	m, err := New(context.Background(), a, leadership.Grant{Owner: "new-owner", Generation: 11}, s)
	if err != nil {
		t.Fatal(err)
	}
	return m, s, a
}
func TestTakeoverBlocksNewTargetAndPrioritizesResume(t *testing.T) {
	m, s, _ := setup(t)
	pending := m.Pending()
	if len(pending) != 1 || pending[0].Action != "제어해제와서비스재개우선" {
		t.Fatal("재개 우선 인계 실패")
	}
	if m.Create(context.Background(), backupjob.Job{ID: "new", Target: "jenkins"}) == nil || s.creates != 0 {
		t.Fatal("미해결 대상의 새 백업 허용")
	}
	if m.Advance(context.Background(), "old", "실패") == nil {
		t.Fatal("실제 대조 없이 인계 작업 진행")
	}
}
func TestConfirmedFailureAllowsNextRequest(t *testing.T) {
	m, s, _ := setup(t)
	if err := m.Reconcile(context.Background(), "old", Observation{Revision: 3, Outcome: "실패확정", ServiceReady: true, NoOutstandingOperation: true}); err != nil {
		t.Fatal(err)
	}
	j := backupjob.Job{ID: "new", Target: "jenkins", SlotKey: "new-slot", ConfigVersion: 1, State: backupjob.Queued}
	if err := m.Create(context.Background(), j); err != nil || s.creates != 1 {
		t.Fatal("해결 후 새 요청 실패")
	}
	if err := m.Advance(context.Background(), "new", "시작"); err != nil {
		t.Fatal(err)
	}
}
func TestUnknownOrRecoveryDoesNotUnblock(t *testing.T) {
	for _, outcome := range []string{"접수불명", "재개필요"} {
		m, _, _ := setup(t)
		if err := m.Reconcile(context.Background(), "old", Observation{Revision: 3, Outcome: outcome}); err != nil {
			t.Fatal(err)
		}
		if m.Create(context.Background(), backupjob.Job{ID: "new", Target: "jenkins"}) == nil {
			t.Fatal("미해결 대상 차단 해제")
		}
	}
}
func TestRunningBackupIsTrackedWithoutRegeneration(t *testing.T) {
	m, s, _ := setup(t)
	if err := m.Reconcile(context.Background(), "old", Observation{Revision: 3, Outcome: "진행중", ServiceReady: true, BackupID: "existing-backup"}); err != nil {
		t.Fatal(err)
	}
	if s.creates != 0 || s.records["old"].Job.BackupID != "existing-backup" {
		t.Fatal("기존 백업 추적 대신 재생성")
	}
	if err := m.Advance(context.Background(), "old", "생성완료"); err != nil {
		t.Fatal(err)
	}
}
func TestStaleObservationAndUnverifiedCompletionRejected(t *testing.T) {
	m, _, _ := setup(t)
	if m.Reconcile(context.Background(), "old", Observation{Revision: 2, Outcome: "실패확정", ServiceReady: true, NoOutstandingOperation: true}) == nil {
		t.Fatal("오래된 관측 반영")
	}
	if m.Reconcile(context.Background(), "old", Observation{Revision: 3, Outcome: "검증완료", ServiceReady: true, NoOutstandingOperation: true, BackupID: "b"}) == nil {
		t.Fatal("검증 없이 완료")
	}
}
func TestAuthorityLossAndSaveFailureKeepBlock(t *testing.T) {
	m, s, a := setup(t)
	a.valid = false
	if m.Reconcile(context.Background(), "old", Observation{Revision: 3, Outcome: "실패확정", ServiceReady: true, NoOutstandingOperation: true}) == nil {
		t.Fatal("권한 상실 후 대조 저장")
	}
	a.valid = true
	s.saveErr = statestore.ErrCommitUnknown
	if m.Reconcile(context.Background(), "old", Observation{Revision: 3, Outcome: "실패확정", ServiceReady: true, NoOutstandingOperation: true}) == nil || len(m.Pending()) != 1 {
		t.Fatal("커밋 불명 후 차단 해제")
	}
}
func TestFailedInitialScanDoesNotStartManager(t *testing.T) {
	s := &mockStore{scanErr: fmt.Errorf("조회실패")}
	if m, err := New(context.Background(), &mockAuthority{valid: true}, leadership.Grant{Owner: "owner", Generation: 1}, s); err == nil || m != nil {
		t.Fatal("미해결 작업 조회 실패 후 운영 시작")
	}
}
