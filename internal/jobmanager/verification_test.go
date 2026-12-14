package jobmanager

import (
	"context"
	"fmt"
	"testing"
	"time"
	"volume-backup-manager/internal/backupjob"
	"volume-backup-manager/internal/statestore"
)

type historyMock struct {
	*mockStore
	rows       []statestore.StoredBackup
	historyErr error
	afterSave  func()
	saves      int
}

func (h *historyMock) ListBackups(context.Context, string) ([]statestore.StoredBackup, error) {
	return h.rows, nil
}
func (h *historyMock) SaveBackup(ctx context.Context, b statestore.BackupRecord, rev uint64) error {
	if h.historyErr != nil {
		return h.historyErr
	}
	h.saves++
	h.rows = append(h.rows, statestore.StoredBackup{Backup: b, Revision: 1})
	if h.afterSave != nil {
		h.afterSave()
	}
	return nil
}
func verificationSetup(t *testing.T) (*Manager, *historyMock, *mockAuthority, *handoverReader) {
	m, s, a, h := handoverSetup(t)
	r := s.records["old"]
	r.Job.State = backupjob.Verifying
	r.Job.ResumeRequired = false
	s.records["old"] = r
	m.checked["old"] = true
	h.backup.Status = "available"
	h.backup.DataTimestamp = "2026-11-15T01:00:00.123456"
	h.snapshot.CreatedAt = "2026-11-15T01:00:00.123456Z"
	history := &historyMock{mockStore: s}
	m.store = history
	return m, history, a, h
}
func TestVerificationHistoryBeforeComplete(t *testing.T) {
	m, s, _, h := verificationSetup(t)
	s.afterSave = func() {
		if s.records["old"].Job.State == backupjob.Complete {
			t.Fatal("이력 저장 전에 완료 확정")
		}
	}
	if e := m.VerifyCinderMetadata(context.Background(), "old", h); e != nil {
		t.Fatal(e)
	}
	if s.records["old"].Job.State != backupjob.Complete || len(s.rows) != 1 || s.rows[0].Backup.Verification != MetadataVerified || s.rows[0].Backup.ParentID != nil || s.rows[0].Backup.SnapshotID != "s1" {
		t.Fatal("백업 이력 또는 완료 상태 오류")
	}
	if _, ok := m.pending["old"]; ok {
		t.Fatal("완료 작업 차단 미해제")
	}
}
func TestVerificationMismatchStoresFailure(t *testing.T) {
	for _, change := range []func(*handoverReader){func(h *handoverReader) { h.backup.VolumeID = "other" }, func(h *handoverReader) { h.backup.DataTimestamp = "2026-11-15T02:00:00Z" }, func(h *handoverReader) { h.backup.IsIncremental = nil }, func(h *handoverReader) { h.backup.Status = "error" }} {
		m, s, _, h := verificationSetup(t)
		change(h)
		if m.VerifyCinderMetadata(context.Background(), "old", h) == nil {
			t.Fatal("불일치 허용")
		}
		if s.records["old"].Job.State != backupjob.NeedsCheck || len(s.rows) != 1 || s.rows[0].Backup.Verification != MetadataRejected || m.checked["old"] {
			t.Fatal("검증 실패 기록 누락")
		}
	}
}
func TestVerificationMissingTimeDoesNotGuess(t *testing.T) {
	m, s, _, h := verificationSetup(t)
	h.backup.DataTimestamp = ""
	h.backup.CreatedAt = "2026-11-15T02:00:00Z"
	if m.VerifyCinderMetadata(context.Background(), "old", h) == nil || len(s.rows) != 0 || s.records["old"].Job.State == backupjob.Complete || m.checked["old"] {
		t.Fatal("데이터 시점을 생성 시각으로 추정")
	}
}
func TestVerificationHistorySaveFailureBlocksComplete(t *testing.T) {
	m, s, _, h := verificationSetup(t)
	s.historyErr = statestore.ErrCommitUnknown
	if m.VerifyCinderMetadata(context.Background(), "old", h) == nil || s.records["old"].Job.State == backupjob.Complete || m.checked["old"] {
		t.Fatal("이력 커밋 불명확 상태에서 완료 확정")
	}
}
func TestVerificationRetryUsesStoredHistory(t *testing.T) {
	m, s, _, h := verificationSetup(t)
	s.afterSave = func() { s.saveErr = fmt.Errorf("작업 저장 실패") }
	if m.VerifyCinderMetadata(context.Background(), "old", h) == nil || m.checked["old"] || s.saves != 1 {
		t.Fatal("작업 저장 실패 처리 오류")
	}
	s.saveErr = nil
	s.afterSave = nil
	if _, e := m.InspectCinder(context.Background(), "old", h, true); e != nil {
		t.Fatal(e)
	}
	if e := m.VerifyCinderMetadata(context.Background(), "old", h); e != nil {
		t.Fatal(e)
	}
	if s.saves != 1 || s.records["old"].Job.State != backupjob.Complete {
		t.Fatal("이력 중복 저장")
	}
}
func TestVerificationAuthorityLossAfterHistory(t *testing.T) {
	m, s, a, h := verificationSetup(t)
	s.afterSave = func() { a.valid = false }
	if m.VerifyCinderMetadata(context.Background(), "old", h) == nil || s.records["old"].Job.State == backupjob.Complete || m.checked["old"] {
		t.Fatal("권한 상실 후 완료 확정")
	}
}
func TestVerificationRejectsConflictingHistory(t *testing.T) {
	m, s, _, h := verificationSetup(t)
	s.rows = []statestore.StoredBackup{{Backup: statestore.BackupRecord{ID: "b1", JobID: "other"}, Revision: 1}}
	if m.VerifyCinderMetadata(context.Background(), "old", h) == nil || s.saves != 0 || s.records["old"].Job.State == backupjob.Complete {
		t.Fatal("다른 이력 덮어쓰기")
	}
}
func TestCinderDataTimeParsing(t *testing.T) {
	a, e := cinderTime("2026-11-15T10:00:00.123456+09:00")
	if e != nil {
		t.Fatal(e)
	}
	b, e := cinderTime("2026-11-15T01:00:00.123456")
	if e != nil || !a.Equal(b) || a.Location() != time.UTC {
		t.Fatal("시점 변환 오류")
	}
	if _, e := cinderTime("잘못된 시각"); e == nil {
		t.Fatal("잘못된 시각 허용")
	}
}
