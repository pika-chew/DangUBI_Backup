package jobmanager

import (
	"context"
	"fmt"
	"reflect"
	"testing"
	"volume-backup-manager/internal/backupjob"
	"volume-backup-manager/internal/statestore"
)

type mockService struct {
	calls []string
	fail  string
	after func(string)
}

func (s *mockService) call(name string) error {
	s.calls = append(s.calls, name)
	if s.after != nil {
		s.after(name)
	}
	if s.fail == name {
		return fmt.Errorf("제어 실패")
	}
	return nil
}
func (s *mockService) PrepareControl(context.Context, string) error { return s.call("제어준비") }
func (s *mockService) Stop(context.Context, string) error           { return s.call("중지") }
func (s *mockService) Flush(context.Context, string) error          { return s.call("쓰기반영") }
func (s *mockService) Resume(context.Context, string) error         { return s.call("재개") }
func (s *mockService) Healthy(context.Context, string) error        { return s.call("정상확인") }
func (s *mockService) CompleteControl(context.Context, string) error {
	return s.call("재개기록완료")
}
func serviceSetup(t *testing.T) (*Manager, *mockStore, *mockAuthority, *mockService) {
	m, s, a := setup(t)
	if e := m.Create(context.Background(), backupjob.Job{ID: "j1", Target: "mysql", SlotKey: "slot1", ConfigVersion: 1, State: backupjob.Queued}); e != nil {
		t.Fatal(e)
	}
	if e := m.Advance(context.Background(), "j1", "시작"); e != nil {
		t.Fatal(e)
	}
	return m, s, a, &mockService{}
}
func TestServicePreparationOrderAndPersistence(t *testing.T) {
	m, s, _, c := serviceSetup(t)
	c.after = func(string) {
		j := s.records["j1"].Job
		if !j.ResumeRequired || !j.ServiceStopRequested {
			t.Fatal("제어 전 재개 정보 미저장")
		}
	}
	if e := m.ProcessService(context.Background(), "j1", c); e != nil {
		t.Fatal(e)
	}
	if !reflect.DeepEqual(c.calls, []string{"제어준비", "중지", "쓰기반영"}) || s.records["j1"].Job.State != backupjob.Snapshotting {
		t.Fatal("중지 순서 오류")
	}
	if m.ProcessService(context.Background(), "j1", c) == nil || len(c.calls) != 3 {
		t.Fatal("중복 중지 허용")
	}
}
func TestServiceStopOrFlushFailureResumesBeforeFailure(t *testing.T) {
	for _, point := range []string{"중지", "쓰기반영"} {
		m, s, _, c := serviceSetup(t)
		c.fail = point
		if m.ProcessService(context.Background(), "j1", c) == nil {
			t.Fatal("제어 실패 무시")
		}
		j := s.records["j1"].Job
		if j.State != backupjob.Resuming || !j.ResumeRequired || !j.FailurePending {
			t.Fatal("재개 필요 누락")
		}
		c.fail = ""
		if e := m.ProcessService(context.Background(), "j1", c); e != nil {
			t.Fatal(e)
		}
		if s.records["j1"].Job.State != backupjob.Failed || s.records["j1"].Job.ResumeRequired {
			t.Fatal("재개 전 실패 확정 또는 재개 후 미종료")
		}
	}
}
func TestServiceRecoveryArmFailureDoesNotStop(t *testing.T) {
	m, s, _, c := serviceSetup(t)
	c.fail = "제어준비"
	if m.ProcessService(context.Background(), "j1", c) == nil || len(c.calls) != 1 || s.records["j1"].Job.State != backupjob.RecoveryNeeded {
		t.Fatal("제어 준비 실패 후 중지")
	}
}
func TestServiceResumeOrderAndHealthFailures(t *testing.T) {
	for _, point := range []string{"", "재개", "정상확인", "재개기록완료"} {
		m, s, _, c := serviceSetup(t)
		r := s.records["j1"]
		r.Job.State = backupjob.Resuming
		r.Job.ResumeRequired = true
		r.Job.SnapshotID = "s1"
		s.records["j1"] = r
		c.fail = point
		e := m.ProcessService(context.Background(), "j1", c)
		j := s.records["j1"].Job
		if point == "" {
			if e != nil || j.State != backupjob.BackingUp || j.ResumeRequired || !reflect.DeepEqual(c.calls, []string{"재개", "정상확인", "재개기록완료"}) {
				t.Fatal("정상 재개 순서 오류")
			}
		} else {
			if e == nil || j.State != backupjob.RecoveryNeeded || !j.ResumeRequired {
				t.Fatal("재개 실패 후 진행 허용")
			}
		}
	}
}
func TestServiceTakeoverOnlyResumes(t *testing.T) {
	m, s, _, c := serviceSetup(t)
	r := s.records["j1"]
	r.Job.State = backupjob.RecoveryNeeded
	r.Job.ResumeRequired = true
	s.records["j1"] = r
	m.checked["j1"] = false
	if e := m.ProcessService(context.Background(), "j1", c); e != nil {
		t.Fatal(e)
	}
	if s.records["j1"].Job.State != backupjob.NeedsCheck || m.checked["j1"] {
		t.Fatal("인계 재개 후 자동 생성 허용")
	}
}
func TestServiceSaveFailurePreventsStop(t *testing.T) {
	m, s, _, c := serviceSetup(t)
	s.saveErr = statestore.ErrConflict
	if m.ProcessService(context.Background(), "j1", c) == nil || len(c.calls) != 0 || m.checked["j1"] {
		t.Fatal("저장 실패 후 제어 실행")
	}
}
func TestServiceAuthorityLossStopsFurtherCalls(t *testing.T) {
	m, s, a, c := serviceSetup(t)
	c.after = func(name string) {
		if name == "중지" {
			a.valid = false
		}
	}
	if m.ProcessService(context.Background(), "j1", c) == nil || !reflect.DeepEqual(c.calls, []string{"제어준비", "중지"}) || !s.records["j1"].Job.ResumeRequired || m.checked["j1"] {
		t.Fatal("권한 상실 후 제어 진행")
	}
}
func TestServiceResumeSaveFailureRemainsBlocked(t *testing.T) {
	m, s, _, c := serviceSetup(t)
	r := s.records["j1"]
	r.Job.State = backupjob.Resuming
	r.Job.ResumeRequired = true
	s.records["j1"] = r
	c.after = func(name string) {
		if name == "재개기록완료" {
			s.saveErr = statestore.ErrConflict
		}
	}
	if m.ProcessService(context.Background(), "j1", c) == nil || m.checked["j1"] || !s.records["j1"].Job.ResumeRequired {
		t.Fatal("재개 결과 저장 실패 후 진행")
	}
}

func TestServiceAndCinderCombinedFlow(t *testing.T) {
	m, s, _, service := serviceSetup(t)
	ctx := context.Background()
	api := &mockCinder{status: "available"}
	q := CinderRequest{VolumeID: "v1", Incremental: true}
	if e := m.ProcessService(ctx, "j1", service); e != nil {
		t.Fatal(e)
	}
	if e := m.ProcessCinder(ctx, "j1", api, q); e != nil {
		t.Fatal(e)
	}
	if e := m.ProcessCinder(ctx, "j1", api, q); e != nil {
		t.Fatal(e)
	}
	if api.backups != 0 {
		t.Fatal("서비스 재개 전 백업 생성")
	}
	if e := m.ProcessService(ctx, "j1", service); e != nil {
		t.Fatal(e)
	}
	if e := m.ProcessCinder(ctx, "j1", api, q); e != nil {
		t.Fatal(e)
	}
	if e := m.ProcessCinder(ctx, "j1", api, q); e != nil {
		t.Fatal(e)
	}
	if s.records["j1"].Job.State != backupjob.Verifying || !reflect.DeepEqual(service.calls, []string{"제어준비", "중지", "쓰기반영", "재개", "정상확인", "재개기록완료"}) {
		t.Fatal("연결 흐름 오류")
	}
}
