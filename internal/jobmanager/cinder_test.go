package jobmanager

import (
	"context"
	"fmt"
	"testing"
	"volume-backup-manager/internal/backupjob"
	"volume-backup-manager/internal/cinder"
	"volume-backup-manager/internal/statestore"
)

type mockCinder struct {
	cinder.Client
	cinder.Reader
	snapshots, backups int
	status             string
	fail               bool
	after              func()
}

func (c *mockCinder) CreateSnapshot(context.Context, string, string) (string, error) {
	c.snapshots++
	if c.after != nil {
		c.after()
	}
	if c.fail {
		return "", fmt.Errorf("응답 단절")
	}
	return "s1", nil
}
func (c *mockCinder) CreateBackup(context.Context, string, string, bool, string) (string, error) {
	c.backups++
	if c.after != nil {
		c.after()
	}
	return "b1", nil
}
func (c *mockCinder) GetSnapshot(context.Context, string) (cinder.Snapshot, error) {
	return cinder.Snapshot{ID: "s1", VolumeID: "v1", Status: c.status}, nil
}
func (c *mockCinder) GetBackup(context.Context, string) (cinder.Backup, error) {
	s := "s1"
	b := true
	return cinder.Backup{ID: "b1", VolumeID: "v1", SnapshotID: &s, IsIncremental: &b, Status: c.status}, nil
}
func cinderSetup(t *testing.T) (*Manager, *mockStore, *mockAuthority, *mockCinder) {
	m, s, a := setup(t)
	j := backupjob.Job{ID: "j1", Target: "mysql", SlotKey: "slot1", ConfigVersion: 1, State: backupjob.Queued}
	if e := m.Create(context.Background(), j); e != nil {
		t.Fatal(e)
	}
	for _, event := range []string{"시작", "준비완료", "종료와쓰기반영확인"} {
		if e := m.Advance(context.Background(), "j1", event); e != nil {
			t.Fatal(e)
		}
	}
	return m, s, a, &mockCinder{status: "available"}
}
func TestCinderFlowPersistsBeforePolling(t *testing.T) {
	m, s, _, c := cinderSetup(t)
	ctx := context.Background()
	q := CinderRequest{VolumeID: "v1", Incremental: true}
	if e := m.ProcessCinder(ctx, "j1", c, q); e != nil {
		t.Fatal(e)
	}
	j := s.records["j1"].Job
	if j.SnapshotID != "s1" || !j.SnapshotRequested || j.State != backupjob.Snapshotting {
		t.Fatal(j)
	}
	if e := m.ProcessCinder(ctx, "j1", c, q); e != nil {
		t.Fatal(e)
	}
	if s.records["j1"].Job.State != backupjob.Resuming || c.backups != 0 {
		t.Fatal("재개 전 백업 생성")
	}
	if e := m.Advance(ctx, "j1", "재개확인"); e != nil {
		t.Fatal(e)
	}
	if e := m.ProcessCinder(ctx, "j1", c, q); e != nil {
		t.Fatal(e)
	}
	if s.records["j1"].Job.BackupID != "b1" {
		t.Fatal("백업 ID 미저장")
	}
	if e := m.ProcessCinder(ctx, "j1", c, q); e != nil {
		t.Fatal(e)
	}
	if s.records["j1"].Job.State != backupjob.Verifying || c.snapshots != 1 || c.backups != 1 {
		t.Fatal("단계 또는 생성 횟수 오류")
	}
}
func TestCinderAmbiguousRequestBlocksRepeat(t *testing.T) {
	m, s, _, c := cinderSetup(t)
	c.fail = true
	q := CinderRequest{VolumeID: "v1"}
	if m.ProcessCinder(context.Background(), "j1", c, q) == nil {
		t.Fatal("불명확 응답 허용")
	}
	if m.ProcessCinder(context.Background(), "j1", c, q) == nil || c.snapshots != 1 || s.records["j1"].Job.State != backupjob.NeedsCheck || !s.records["j1"].Job.ResumeRequired {
		t.Fatal("중복 차단 또는 재개 표시 오류")
	}
}
func TestCinderIDSaveFailureBlocksRepeat(t *testing.T) {
	m, s, _, c := cinderSetup(t)
	c.after = func() { s.saveErr = statestore.ErrConflict }
	q := CinderRequest{VolumeID: "v1"}
	if m.ProcessCinder(context.Background(), "j1", c, q) == nil {
		t.Fatal("저장 실패 누락")
	}
	s.saveErr = nil
	if m.ProcessCinder(context.Background(), "j1", c, q) == nil || c.snapshots != 1 {
		t.Fatal("ID 저장 실패 후 재생성")
	}
	if !s.records["j1"].Job.SnapshotRequested {
		t.Fatal("요청 의도 미저장")
	}
}
func TestCinderAuthorityLossBlocksRepeat(t *testing.T) {
	m, _, a, c := cinderSetup(t)
	c.after = func() { a.valid = false }
	q := CinderRequest{VolumeID: "v1"}
	if m.ProcessCinder(context.Background(), "j1", c, q) == nil {
		t.Fatal("권한 상실 누락")
	}
	a.valid = true
	if m.ProcessCinder(context.Background(), "j1", c, q) == nil || c.snapshots != 1 {
		t.Fatal("권한 상실 후 재생성")
	}
}
func TestCinderOriginalCannotChange(t *testing.T) {
	m, _, _, c := cinderSetup(t)
	ctx := context.Background()
	if e := m.ProcessCinder(ctx, "j1", c, CinderRequest{VolumeID: "v1"}); e != nil {
		t.Fatal(e)
	}
	if m.ProcessCinder(ctx, "j1", c, CinderRequest{VolumeID: "v2"}) == nil || c.snapshots != 1 {
		t.Fatal("원본 변경 허용")
	}
}

func TestCinderIntentSavedBeforeRequest(t *testing.T) {
	m, s, _, c := cinderSetup(t)
	c.after = func() {
		if !s.records["j1"].Job.SnapshotRequested {
			t.Fatal("생성 전 의도 미저장")
		}
	}
	if e := m.ProcessCinder(context.Background(), "j1", c, CinderRequest{VolumeID: "v1"}); e != nil {
		t.Fatal(e)
	}
}

func TestCinderSnapshotErrorRequiresResume(t *testing.T) {
	m, s, _, c := cinderSetup(t)
	ctx := context.Background()
	q := CinderRequest{VolumeID: "v1"}
	if e := m.ProcessCinder(ctx, "j1", c, q); e != nil {
		t.Fatal(e)
	}
	c.status = "error"
	if e := m.ProcessCinder(ctx, "j1", c, q); e != nil {
		t.Fatal(e)
	}
	j := s.records["j1"].Job
	if j.State != backupjob.Resuming || !j.ResumeRequired || !j.FailurePending || c.backups != 0 {
		t.Fatal("오류 후 재개 누락")
	}
}
