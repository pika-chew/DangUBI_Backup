package statestore

import (
	"context"
	"database/sql/driver"
	"errors"
	"testing"
	"volume-backup-manager/internal/backupjob"
	"volume-backup-manager/internal/leadership"
)

func TestSQLAuthorityActivationAndStaleGeneration(t *testing.T) {
	for _, affected := range []int64{1, 0} {
		steps := []sqlStep{{kind: "begin"}, {kind: "exec", contains: "UPDATE backup_leadership SET owner=?", affected: affected, check: func(args []driver.NamedValue) {
			if args[1].Value != int64(11) {
				t.Error("새 권한 세대가 저장되지 않았습니다")
			}
		}}}
		if affected == 1 {
			steps = append(steps, sqlStep{kind: "commit"})
		} else {
			steps = append(steps, sqlStep{kind: "rollback"})
		}
		r := repository(t, steps...)
		bound, err := r.WithAuthority(context.Background(), sqlTestAuthority{}, leadership.Grant{Owner: "new-owner", Generation: 11})
		if affected == 1 {
			if err != nil || bound.grant.Generation != 11 {
				t.Fatal("권한 세대 활성화 실패")
			}
		} else if !errors.Is(err, leadership.ErrNotLeader) {
			t.Fatal("이전 세대 DB 등록 허용")
		}
	}
}
func TestSQLWriteWithoutAuthorityDoesNotReachDB(t *testing.T) {
	r := repository(t)
	r.authority = nil
	if err := r.CreateJob(context.Background(), job("a", "예약1")); !errors.Is(err, leadership.ErrNotLeader) {
		t.Fatal("권한 없이 DB 쓰기")
	}
}
func TestSQLFenceRejectsStaleWriter(t *testing.T) {
	r := repository(t, sqlStep{kind: "begin"}, sqlStep{kind: "exec", contains: "UPDATE backup_leadership SET revision=revision+1", affected: 0}, sqlStep{kind: "rollback"})
	if err := r.CreateJob(context.Background(), job("a", "예약1")); !errors.Is(err, leadership.ErrNotLeader) {
		t.Fatal("DB에 등록된 새 세대 무시")
	}
}

type losingAuthority struct{ calls int }

func (a *losingAuthority) Acquire(context.Context) (leadership.Grant, error) {
	return leadership.Grant{}, nil
}
func (a *losingAuthority) Release(context.Context, leadership.Grant) error { return nil }
func (a *losingAuthority) Validate(context.Context, leadership.Grant) error {
	a.calls++
	if a.calls > 1 {
		return leadership.ErrNotLeader
	}
	return nil
}
func TestSQLAuthorityLossBeforeCommitRollsBack(t *testing.T) {
	r := repository(t, sqlStep{kind: "begin"}, execStep("INSERT INTO backup_jobs"), execStep("backup_job_events"), sqlStep{kind: "rollback"})
	r.authority = &losingAuthority{}
	if err := r.CreateJob(context.Background(), job("a", "예약1")); !errors.Is(err, leadership.ErrNotLeader) {
		t.Fatal("커밋 전 권한 상실 무시")
	}
}
func TestSQLUnresolvedScanIncludesAllTargets(t *testing.T) {
	j := job("a", "예약1")
	j.State = backupjob.NeedsCheck
	r := repository(t, sqlStep{kind: "query", contains: "WHERE active_target IS NOT NULL", columns: []string{"job_json", "revision"}, rows: [][]driver.Value{{encoded(t, j), int64(2)}}})
	rows, err := r.ListUnresolvedJobs(context.Background())
	if err != nil || len(rows) != 1 || rows[0].Job.ID != "a" {
		t.Fatal("미해결 작업 인계 조회 실패")
	}
}
