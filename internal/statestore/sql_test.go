package statestore

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"
	"volume-backup-manager/internal/backupjob"
	"volume-backup-manager/internal/config"
	"volume-backup-manager/internal/leadership"
)

type sqlStep struct {
	kind     string
	contains string
	err      error
	affected int64
	rows     [][]driver.Value
	columns  []string
	check    func([]driver.NamedValue)
}

func TestHistoryQueriesNeedNoLeadershipAndOnlySelect(t *testing.T) {
	r := repository(t,
		sqlStep{kind: "query", contains: "SELECT job_json,revision FROM backup_jobs", columns: []string{"job_json", "revision"}},
		sqlStep{kind: "query", contains: "SELECT record_json,revision FROM backup_records", columns: []string{"record_json", "revision"}},
	)
	r.authority = nil
	r.grant = leadership.Grant{}
	if rows, e := r.ListJobs(context.Background(), "mysql"); e != nil || len(rows) != 0 {
		t.Fatal("실행 권한 없는 작업 조회 실패", e)
	}
	if rows, e := r.ListBackups(context.Background(), "mysql"); e != nil || len(rows) != 0 {
		t.Fatal("실행 권한 없는 백업 조회 실패", e)
	}
}

type script struct {
	t     *testing.T
	steps []sqlStep
}

func (s *script) take(kind, query string, args []driver.NamedValue) sqlStep {
	s.t.Helper()
	if len(s.steps) == 0 {
		s.t.Fatalf("예상하지 못한 DB 동작: %s", kind)
	}
	next := s.steps[0]
	s.steps = s.steps[1:]
	if next.kind != kind || !strings.Contains(query, next.contains) {
		s.t.Fatalf("DB 호출 순서·쿼리 오류: %s %s", kind, query)
	}
	if next.check != nil {
		next.check(args)
	}
	return next
}

type connector struct{ s *script }

func (c connector) Connect(context.Context) (driver.Conn, error) { return &fakeConn{s: c.s}, nil }
func (c connector) Driver() driver.Driver                        { return noOpenDriver{} }

type noOpenDriver struct{}

func (noOpenDriver) Open(string) (driver.Conn, error) {
	return nil, fmt.Errorf("실제 연결 미지원")
}

type fakeConn struct{ s *script }

func (c *fakeConn) Prepare(string) (driver.Stmt, error) {
	return nil, fmt.Errorf("준비된 명령 미지원")
}
func (c *fakeConn) Close() error { return nil }
func (c *fakeConn) Begin() (driver.Tx, error) {
	return c.BeginTx(context.Background(), driver.TxOptions{})
}
func (c *fakeConn) BeginTx(ctx context.Context, o driver.TxOptions) (driver.Tx, error) {
	x := c.s.take("begin", "", nil)
	if x.err != nil {
		return nil, x.err
	}
	return &fakeTx{s: c.s}, nil
}
func (c *fakeConn) ExecContext(ctx context.Context, q string, args []driver.NamedValue) (driver.Result, error) {
	x := c.s.take("exec", q, args)
	if x.err != nil {
		return nil, x.err
	}
	return driver.RowsAffected(x.affected), nil
}
func (c *fakeConn) QueryContext(ctx context.Context, q string, args []driver.NamedValue) (driver.Rows, error) {
	x := c.s.take("query", q, args)
	if x.err != nil {
		return nil, x.err
	}
	return &fakeRows{data: x.rows, columns: x.columns}, nil
}

type fakeTx struct{ s *script }

func (x *fakeTx) Commit() error   { return x.s.take("commit", "", nil).err }
func (x *fakeTx) Rollback() error { return x.s.take("rollback", "", nil).err }

type fakeRows struct {
	data    [][]driver.Value
	columns []string
	index   int
}

func (r *fakeRows) Columns() []string { return r.columns }
func (r *fakeRows) Close() error      { return nil }
func (r *fakeRows) Next(dest []driver.Value) error {
	if r.index >= len(r.data) {
		return io.EOF
	}
	copy(dest, r.data[r.index])
	r.index++
	return nil
}
func repository(t *testing.T, steps ...sqlStep) *SQLStore {
	t.Helper()
	var guarded []sqlStep
	for i, step := range steps {
		guarded = append(guarded, step)
		if step.kind == "begin" && (i+1 >= len(steps) || !strings.Contains(steps[i+1].contains, "backup_leadership")) {
			guarded = append(guarded, execStep("UPDATE backup_leadership SET revision=revision+1"))
		}
	}
	s := &script{t: t, steps: guarded}
	db := sql.OpenDB(connector{s})
	db.SetMaxOpenConns(1)
	t.Cleanup(func() {
		db.Close()
		if len(s.steps) != 0 {
			t.Errorf("실행되지 않은 DB 단계: %d", len(s.steps))
		}
	})
	repo, err := newSQL(db)
	if err != nil {
		t.Fatal(err)
	}
	repo.authority = sqlTestAuthority{}
	repo.grant = leadership.Grant{Owner: "mock-owner", Generation: 10}
	return repo
}

type sqlTestAuthority struct{ invalid bool }

func (sqlTestAuthority) Acquire(context.Context) (leadership.Grant, error) {
	return leadership.Grant{}, nil
}
func (sqlTestAuthority) Release(context.Context, leadership.Grant) error { return nil }
func (a sqlTestAuthority) Validate(context.Context, leadership.Grant) error {
	if a.invalid {
		return leadership.ErrNotLeader
	}
	return nil
}
func execStep(query string) sqlStep { return sqlStep{kind: "exec", contains: query, affected: 1} }
func encoded(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestSQLTargetVersionRoundTrip(t *testing.T) {
	target := config.Defaults()[1]
	payload := encoded(t, target)
	r := repository(t, sqlStep{kind: "begin"}, sqlStep{kind: "query", contains: "SELECT config_json FROM backup_target_versions", columns: []string{"config_json"}}, execStep("INSERT INTO backup_target_versions"), sqlStep{kind: "commit"}, sqlStep{kind: "query", contains: "config_version=?", columns: []string{"config_json"}, rows: [][]driver.Value{{payload}}})
	if err := r.SaveTarget(context.Background(), target); err != nil {
		t.Fatal(err)
	}
	got, err := r.GetTarget(context.Background(), target.Name, target.Version)
	if err != nil || got.VolumeID != target.VolumeID {
		t.Fatal("설정 버전 복원 실패")
	}
}

func TestSameTargetVersionCanBeRegisteredAfterEveryActivation(t *testing.T) {
	target := config.Defaults()[1]
	payload := encoded(t, target)
	var steps []sqlStep
	for range 2 {
		steps = append(steps, sqlStep{kind: "begin"}, sqlStep{kind: "query", contains: "SELECT config_json FROM backup_target_versions", columns: []string{"config_json"}, rows: [][]driver.Value{{payload}}}, sqlStep{kind: "commit"})
	}
	repo := repository(t, steps...)
	for range 2 {
		if err := repo.SaveTarget(context.Background(), target); err != nil {
			t.Fatal("같은 설정 재등록 실패", err)
		}
	}
}

func TestExistingVersionCannotBeOverwrittenWithDifferentPolicy(t *testing.T) {
	target := config.Defaults()[1]
	payload := encoded(t, target)
	repo := repository(t, sqlStep{kind: "begin"}, sqlStep{kind: "query", contains: "SELECT config_json FROM backup_target_versions", columns: []string{"config_json"}, rows: [][]driver.Value{{payload}}}, sqlStep{kind: "rollback"})
	target.Retention.Days = 7
	if err := repo.SaveTarget(context.Background(), target); !errors.Is(err, ErrConflict) {
		t.Fatal("같은 버전의 다른 설정을 허용했습니다", err)
	}
}
func TestSQLJobCreateAndEventAtomic(t *testing.T) {
	j := job("a", "예약1")
	r := repository(t, sqlStep{kind: "begin"}, sqlStep{kind: "exec", contains: "VALUES (?,?,?,?,?,?,1,?,?)", affected: 1, check: func(args []driver.NamedValue) {
		if args[3].Value != "예약1" || args[4].Value != "시험대상" {
			t.Error("중복 방지 키 누락")
		}
	}}, execStep("INSERT INTO backup_job_events"), sqlStep{kind: "commit"})
	if err := r.CreateJob(context.Background(), j); err != nil {
		t.Fatal(err)
	}
}
func TestSQLEventFailureRollsBackJob(t *testing.T) {
	r := repository(t, sqlStep{kind: "begin"}, execStep("INSERT INTO backup_jobs"), sqlStep{kind: "exec", contains: "backup_job_events", err: errors.New("private-dsn")}, sqlStep{kind: "rollback"})
	err := r.CreateJob(context.Background(), job("a", "예약1"))
	if err == nil || strings.Contains(err.Error(), "private-dsn") {
		t.Fatal("원자성 실패 또는 DB 비밀 노출")
	}
}
func TestSQLCommitUnknownIsNotSuccess(t *testing.T) {
	r := repository(t, sqlStep{kind: "begin"}, execStep("INSERT INTO backup_jobs"), execStep("INSERT INTO backup_job_events"), sqlStep{kind: "commit", err: errors.New("통신단절")})
	if err := r.CreateJob(context.Background(), job("a", "예약1")); !errors.Is(err, ErrCommitUnknown) {
		t.Fatal("커밋 불명 처리 오류")
	}
}
func TestSQLCASConflictDoesNotAppendEvent(t *testing.T) {
	r := repository(t, sqlStep{kind: "begin"}, sqlStep{kind: "exec", contains: "AND revision=?", affected: 0}, sqlStep{kind: "rollback"})
	j := job("a", "예약1")
	j.State = backupjob.Checking
	if err := r.SaveJob(context.Background(), j, 1); !errors.Is(err, ErrConflict) {
		t.Fatal("오래된 버전 덮어쓰기 허용")
	}
}
func TestSQLTerminalReleasesUnresolvedTarget(t *testing.T) {
	r := repository(t, sqlStep{kind: "begin"}, sqlStep{kind: "exec", contains: "UPDATE backup_jobs", affected: 1, check: func(args []driver.NamedValue) {
		if args[0].Value != nil {
			t.Error("종료 작업의 대상 잠금 미해제")
		}
	}}, execStep("backup_job_events"), sqlStep{kind: "commit"})
	j := job("a", "예약1")
	j.State = backupjob.Failed
	if err := r.SaveJob(context.Background(), j, 2); err != nil {
		t.Fatal(err)
	}
}
func TestSQLRejectsOutstandingRecoveryBeforeDB(t *testing.T) {
	r := repository(t)
	j := job("a", "예약1")
	j.State = backupjob.Failed
	j.ResumeRequired = true
	if err := r.SaveJob(context.Background(), j, 1); err == nil {
		t.Fatal("재개 필요 상태 종료 허용")
	}
}
func TestSQLJobReadAndMissing(t *testing.T) {
	j := job("a", "예약1")
	r := repository(t, sqlStep{kind: "query", contains: "WHERE job_id=?", columns: []string{"job_json", "revision"}, rows: [][]driver.Value{{encoded(t, j), int64(3)}}}, sqlStep{kind: "query", contains: "WHERE job_id=?", columns: []string{"job_json", "revision"}})
	got, err := r.GetJob(context.Background(), "a")
	if err != nil || got.Revision != 3 || got.Job.ConfigVersion != 1 {
		t.Fatal("작업 복원 실패")
	}
	if _, err := r.GetJob(context.Background(), "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatal("미존재 오류 구분 실패")
	}
}
func TestSQLListRejectsCorruptedOrWrongTarget(t *testing.T) {
	for _, payload := range []string{`{`, encoded(t, job("a", "예약1"))} {
		r := repository(t, sqlStep{kind: "query", contains: "WHERE target_name=?", columns: []string{"job_json", "revision"}, rows: [][]driver.Value{{payload, int64(1)}}})
		if items, err := r.ListJobs(context.Background(), "다른대상"); err == nil || items != nil {
			t.Fatal("불완전 목록 반환")
		}
	}
}
func TestSQLBackupRegistrationAndRead(t *testing.T) {
	b := BackupRecord{ID: "b", JobID: "a", Target: "시험대상", VolumeID: "v", State: "available", DataTime: time.Now().UTC()}
	r := repository(t, sqlStep{kind: "begin"}, sqlStep{kind: "query", contains: "SELECT target_name", columns: []string{"target_name"}, rows: [][]driver.Value{{"시험대상"}}}, execStep("INSERT INTO backup_records"), execStep("backup_job_events"), sqlStep{kind: "commit"}, sqlStep{kind: "query", contains: "SELECT record_json", columns: []string{"record_json", "revision"}, rows: [][]driver.Value{{encoded(t, b), int64(1)}}})
	if err := r.SaveBackup(context.Background(), b, 0); err != nil {
		t.Fatal(err)
	}
	items, err := r.ListBackups(context.Background(), "시험대상")
	if err != nil || len(items) != 1 || items[0].Backup.ParentID != nil {
		t.Fatal("미제공 부모 정보 손실")
	}
}
func TestSQLBackupCannotUseDifferentJobTarget(t *testing.T) {
	r := repository(t, sqlStep{kind: "begin"}, sqlStep{kind: "query", contains: "SELECT target_name", columns: []string{"target_name"}, rows: [][]driver.Value{{"다른대상"}}}, sqlStep{kind: "rollback"})
	b := BackupRecord{ID: "b", JobID: "a", Target: "시험대상", VolumeID: "v", State: "available", DataTime: time.Now().UTC()}
	if err := r.SaveBackup(context.Background(), b, 0); !errors.Is(err, ErrConflict) {
		t.Fatal("다른 대상 작업에 백업 연결")
	}
}
func TestSQLQueryArgumentsAreBound(t *testing.T) {
	name := "target' OR 1=1 --"
	r := repository(t, sqlStep{kind: "query", contains: "WHERE target_name=?", columns: []string{"job_json", "revision"}, check: func(args []driver.NamedValue) {
		if len(args) != 1 || args[0].Value != name {
			t.Error("조회 인자 바인딩 실패")
		}
	}})
	if _, err := r.ListJobs(context.Background(), name); err != nil {
		t.Fatal(err)
	}
}
