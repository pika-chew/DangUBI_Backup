package jobmanager

import (
	"context"
	"fmt"
	"testing"
	"volume-backup-manager/internal/backupjob"
	"volume-backup-manager/internal/cinder"
	"volume-backup-manager/internal/leadership"
)

type handoverReader struct {
	cinder.Reader
	volume   cinder.Volume
	snapshot cinder.Snapshot
	backup   cinder.Backup
	err      error
	after    func()
	reads    int
}

func (h *handoverReader) GetVolume(context.Context, string) (cinder.Volume, error) {
	h.reads++
	if h.after != nil {
		h.after()
	}
	return h.volume, h.err
}
func (h *handoverReader) GetSnapshot(context.Context, string) (cinder.Snapshot, error) {
	h.reads++
	return h.snapshot, h.err
}
func (h *handoverReader) GetBackup(context.Context, string) (cinder.Backup, error) {
	h.reads++
	return h.backup, h.err
}
func handoverSetup(t *testing.T) (*Manager, *mockStore, *mockAuthority, *handoverReader) {
	m, s, a := setup(t)
	r := s.records["old"]
	r.Job.CinderVolumeID = "v1"
	r.Job.SnapshotID = "s1"
	r.Job.BackupID = "b1"
	r.Job.BackupRequested = true
	r.Job.SnapshotRequested = true
	r.Job.CinderIncremental = true
	s.records["old"] = r
	sid := "s1"
	inc := true
	h := &handoverReader{volume: cinder.Volume{ID: "v1", Status: "in-use"}, snapshot: cinder.Snapshot{ID: "s1", VolumeID: "v1", Status: "available"}, backup: cinder.Backup{ID: "b1", VolumeID: "v1", SnapshotID: &sid, IsIncremental: &inc, Status: "creating"}}
	return m, s, a, h
}
func TestCinderHandoverExistingBackup(t *testing.T) {
	for _, status := range []string{"creating", "available"} {
		m, s, _, h := handoverSetup(t)
		h.backup.Status = status
		result, e := m.InspectCinder(context.Background(), "old", h, true)
		if e != nil {
			t.Fatal(e)
		}
		want := backupjob.BackingUp
		if status == "available" {
			want = backupjob.Verifying
		}
		if result.State != want || s.records["old"].Job.ResumeRequired || !m.checked["old"] || h.reads != 3 {
			t.Fatal("기존 자원 인계 오류")
		}
	}
}
func TestCinderHandoverResumePriority(t *testing.T) {
	m, s, _, h := handoverSetup(t)
	result, e := m.InspectCinder(context.Background(), "old", h, false)
	if e != nil {
		t.Fatal(e)
	}
	if result.State != backupjob.RecoveryNeeded || !s.records["old"].Job.ResumeRequired || m.checked["old"] {
		t.Fatal("서비스 재개 우선 누락")
	}
}
func TestCinderHandoverSnapshotReadyForResume(t *testing.T) {
	m, s, _, h := handoverSetup(t)
	r := s.records["old"]
	r.Job.BackupID = ""
	r.Job.BackupRequested = false
	s.records["old"] = r
	result, e := m.InspectCinder(context.Background(), "old", h, false)
	if e != nil {
		t.Fatal(e)
	}
	if result.State != backupjob.Resuming || !m.checked["old"] {
		t.Fatal("스냅샷 후 재개 단계 오류")
	}
}
func TestCinderHandoverUnknownIDNeverMeansAbsent(t *testing.T) {
	m, s, _, h := handoverSetup(t)
	r := s.records["old"]
	r.Job.BackupID = ""
	s.records["old"] = r
	result, e := m.InspectCinder(context.Background(), "old", h, true)
	if e != nil {
		t.Fatal(e)
	}
	if result.State != backupjob.NeedsCheck || m.checked["old"] || h.reads != 2 {
		t.Fatal("ID 없는 요청을 미접수로 추정")
	}
}
func TestCinderHandoverRejectsMismatchAndError(t *testing.T) {
	for _, change := range []func(*handoverReader){func(h *handoverReader) { h.backup.VolumeID = "other" }, func(h *handoverReader) { h.backup.IsIncremental = nil }, func(h *handoverReader) { h.backup.Status = "error" }, func(h *handoverReader) { h.volume.Status = "error" }} {
		m, _, _, h := handoverSetup(t)
		change(h)
		result, e := m.InspectCinder(context.Background(), "old", h, true)
		if e != nil {
			t.Fatal(e)
		}
		if result.State != backupjob.NeedsCheck || m.checked["old"] {
			t.Fatal("불명확 자원 진행 허용")
		}
	}
}
func TestCinderHandoverReadFailureKeepsBlocked(t *testing.T) {
	m, s, _, h := handoverSetup(t)
	h.err = &cinder.APIError{StatusCode: 404}
	before := s.records["old"].Revision
	if _, e := m.InspectCinder(context.Background(), "old", h, true); e == nil {
		t.Fatal("404 무시")
	}
	if m.checked["old"] || s.records["old"].Revision != before {
		t.Fatal("실패 조회를 대조 완료로 저장")
	}
}
func TestCinderHandoverLostAuthorityOrSaveFailure(t *testing.T) {
	for _, lost := range []bool{true, false} {
		m, s, a, h := handoverSetup(t)
		before := s.records["old"].Revision
		if lost {
			h.after = func() { a.valid = false }
		} else {
			s.saveErr = fmt.Errorf("저장 실패")
		}
		if _, e := m.InspectCinder(context.Background(), "old", h, true); e == nil {
			t.Fatal("오류 무시")
		}
		if m.checked["old"] || s.records["old"].Revision != before {
			t.Fatal("실패 후 진행 허용")
		}
		if lost && a.Validate(context.Background(), leadership.Grant{}) == nil {
			t.Fatal("시험 권한 상태 오류")
		}
	}
}
