package main

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"volume-backup-manager/internal/backupjob"
	"volume-backup-manager/internal/statestore"
)

type fakeHistory struct {
	jobs                          []statestore.JobRecord
	backups                       []statestore.StoredBackup
	fail, closeFail               bool
	jobReads, backupReads, closed int
}

func (f *fakeHistory) ListJobs(ctx context.Context, target string) ([]statestore.JobRecord, error) {
	f.jobReads++
	if _, ok := ctx.Deadline(); !ok {
		return nil, fmt.Errorf("기한 없음")
	}
	if f.fail {
		return f.jobs, fmt.Errorf("내부 비밀 오류")
	}
	return f.jobs, nil
}
func (f *fakeHistory) ListBackups(context.Context, string) ([]statestore.StoredBackup, error) {
	f.backupReads++
	if f.fail {
		return f.backups, fmt.Errorf("내부 비밀 오류")
	}
	return f.backups, nil
}
func (f *fakeHistory) Close() error {
	f.closed++
	if f.closeFail {
		return fmt.Errorf("내부 비밀 오류")
	}
	return nil
}
func historySettings(t *testing.T) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "database.json")
	if e := os.WriteFile(p, []byte(`{"host":"database.invalid","database":"volume_backup_manager","username":"volume_backup_manager","credentials_file":"absent.private.json"}`), 0600); e != nil {
		t.Fatal(e)
	}
	return p
}
func TestHistoryStatusShowsStoredJobsOnly(t *testing.T) {
	h := &fakeHistory{jobs: []statestore.JobRecord{{Job: backupjob.Job{ID: "j1", Target: "mysql", State: backupjob.RecoveryNeeded, ResumeRequired: true, SnapshotID: "s1"}, Revision: 3}}}
	var out, errs bytes.Buffer
	code := runWithHistory([]string{"status", "--settings", historySettings(t), "mysql"}, &out, &errs, nil, func(context.Context, statestore.MariaDBSettings) (historyReader, error) { return h, nil })
	if code != 0 || h.jobReads != 1 || h.backupReads != 0 || h.closed != 1 || !strings.Contains(out.String(), "복구필요") || !strings.Contains(out.String(), "관리기 DB 저장 이력") || !strings.Contains(out.String(), `"서비스_재개_필요": true`) {
		t.Fatalf("상태 조회 오류: %d %s %s", code, out.String(), errs.String())
	}
}
func TestHistoryListPreservesUnknownVerificationAndParent(t *testing.T) {
	h := &fakeHistory{backups: []statestore.StoredBackup{{Backup: statestore.BackupRecord{ID: "b1", Target: "mysql", DataTime: time.Date(2026, 11, 15, 1, 0, 0, 0, time.UTC)}, Revision: 1}}}
	var out, errs bytes.Buffer
	code := runWithHistory([]string{"list", "--settings", historySettings(t), "mysql"}, &out, &errs, nil, func(context.Context, statestore.MariaDBSettings) (historyReader, error) { return h, nil })
	if code != 0 || h.backupReads != 1 || h.jobReads != 0 || h.closed != 1 || !strings.Contains(out.String(), `"부모_ID": null`) || !strings.Contains(out.String(), `"증분_여부": null`) || !strings.Contains(out.String(), "미기록·복구 검증 여부 확인 필요") {
		t.Fatal(out.String(), errs.String())
	}
}
func TestHistoryEmptyListsAreArrays(t *testing.T) {
	for _, command := range []string{"status", "list"} {
		h := &fakeHistory{}
		var out, errs bytes.Buffer
		code := runWithHistory([]string{command, "--settings", historySettings(t), "unknown"}, &out, &errs, nil, func(context.Context, statestore.MariaDBSettings) (historyReader, error) { return h, nil })
		if code != 0 || !strings.Contains(out.String(), "[]") || h.closed != 1 {
			t.Fatal("빈 이력 조회 오류")
		}
	}
}
func TestHistoryFailuresProduceNoPartialOutput(t *testing.T) {
	for _, closeFail := range []bool{false, true} {
		for _, command := range []string{"status", "list"} {
			h := &fakeHistory{fail: !closeFail, closeFail: closeFail}
			var out, errs bytes.Buffer
			code := runWithHistory([]string{command, "--settings", historySettings(t), "mysql"}, &out, &errs, nil, func(context.Context, statestore.MariaDBSettings) (historyReader, error) { return h, nil })
			if code != 1 || out.Len() != 0 || h.closed != 1 || strings.Contains(errs.String(), "비밀") {
				t.Fatal("실패 결과 또는 원본 오류 노출")
			}
		}
	}
}
func TestHistoryArgumentsRejectBeforeConnecting(t *testing.T) {
	p := historySettings(t)
	for _, args := range [][]string{{"status", "--settings", p}, {"list", "--settings", p, "mysql", "jenkins"}, {"status", "--settings", p, "--connection", "other", "mysql"}, {"status", "--settings", p, " bad"}, {"list", "mysql", "--settings", p}} {
		var out, errs bytes.Buffer
		code := runWithHistory(args, &out, &errs, nil, func(context.Context, statestore.MariaDBSettings) (historyReader, error) {
			t.Fatal("잘못된 인자로 접속")
			return nil, nil
		})
		if code != 2 || out.Len() != 0 {
			t.Fatal("인자 오류 처리 실패")
		}
	}
}
func TestHistoryRejectsDifferentTarget(t *testing.T) {
	h := &fakeHistory{jobs: []statestore.JobRecord{{Job: backupjob.Job{ID: "j1", Target: "other"}, Revision: 1}}}
	var out, errs bytes.Buffer
	code := runWithHistory([]string{"status", "--settings", historySettings(t), "mysql"}, &out, &errs, nil, func(context.Context, statestore.MariaDBSettings) (historyReader, error) { return h, nil })
	if code != 1 || out.Len() != 0 || h.closed != 1 {
		t.Fatal("다른 대상 이력 노출")
	}
}
func TestHistoryRejectsOpenStackDBBeforeConnecting(t *testing.T) {
	p := filepath.Join(t.TempDir(), "database.json")
	if e := os.WriteFile(p, []byte(`{"host":"database.invalid","database":"cinder","username":"volume_backup_manager","credentials_file":"absent.private.json"}`), 0600); e != nil {
		t.Fatal(e)
	}
	var out, errs bytes.Buffer
	if runWithHistory([]string{"status", "--settings", p, "mysql"}, &out, &errs, nil, func(context.Context, statestore.MariaDBSettings) (historyReader, error) {
		t.Fatal("기존 DB 접속")
		return nil, nil
	}) != 1 || out.Len() != 0 {
		t.Fatal("기존 DB 설정 허용")
	}
}
