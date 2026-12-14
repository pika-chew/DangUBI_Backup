package statestore

import (
	"context"
	"crypto/rand"
	"database/sql"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"time"
	"unicode/utf8"
	"volume-backup-manager/internal/backupjob"
	"volume-backup-manager/internal/config"
	"volume-backup-manager/internal/leadership"
)

// Schema는 자동 적용하지 않습니다. DDL은 운영 승인 범위와 분리합니다.
//
//go:embed schema.sql
var Schema string

var ErrConflict = errors.New("저장 버전 충돌 또는 작업 식별 정보 불일치")
var ErrNotFound = errors.New("저장된 기록이 없습니다")
var ErrCommitUnknown = errors.New("커밋 결과 확인 필요: 동일 요청을 다시 생성하지 말고 기록을 조회하십시오")

const RestoreVerificationPassed = "메타데이터·복구검증완료"

type JobRecord struct {
	Job      backupjob.Job
	Revision uint64
}
type BackupRecord struct {
	SnapshotCleanupAttempts int
	SnapshotRetryAt         int64
	PruneState              string
	SnapshotCleanup         string
	SnapshotID              string
	ID                      string
	JobID                   string
	Target                  string
	VolumeID                string
	DataTime                time.Time
	State                   string
	Incremental             *bool
	ParentID                *string
	Verification            string
	RestoreVerified         bool // 실제 복구 검증 결과용입니다. 현재 메타데이터 검증 경로는 설정하지 않습니다.
}
type StoredBackup struct {
	Backup   BackupRecord
	Revision uint64
}

type Repository interface {
	SaveTarget(context.Context, config.Target) error
	GetTarget(context.Context, string, int) (config.Target, error)
	CreateJob(context.Context, backupjob.Job) error
	SaveJob(context.Context, backupjob.Job, uint64) error
	GetJob(context.Context, string) (JobRecord, error)
	ListJobs(context.Context, string) ([]JobRecord, error)
	ListUnresolvedJobs(context.Context) ([]JobRecord, error)
	SaveBackup(context.Context, BackupRecord, uint64) error
	ListBackups(context.Context, string) ([]StoredBackup, error)
}

// SQLStore는 호출자가 구성한 database/sql 연결을 사용하며 DB·계정·테이블을 만들지 않습니다.
type SQLStore struct {
	db        *sql.DB
	authority leadership.Authority
	grant     leadership.Grant
}

var _ Repository = (*SQLStore)(nil)

func newSQL(db *sql.DB) (*SQLStore, error) {
	if db == nil {
		return nil, fmt.Errorf("DB 연결이 필요합니다")
	}
	return &SQLStore{db: db}, nil
}
func key(value string, max int) bool {
	return value != "" && utf8.ValidString(value) && utf8.RuneCountInString(value) <= max && strings.TrimSpace(value) == value && !strings.ContainsAny(value, "\x00\r\n")
}
func marshal(value any) (string, error) {
	data, err := json.Marshal(value)
	if err != nil || len(data) > 64<<10 {
		return "", fmt.Errorf("저장 정보의 형식 또는 크기가 올바르지 않습니다")
	}
	return string(data), nil
}
func validJob(j backupjob.Job) bool {
	if !key(j.ID, 128) || !key(j.Target, 128) || !key(j.SlotKey, 255) || j.ConfigVersion < 1 {
		return false
	}
	switch j.State {
	case backupjob.Queued, backupjob.Checking, backupjob.Stopping, backupjob.Snapshotting, backupjob.Resuming, backupjob.BackingUp, backupjob.Verifying, backupjob.Complete, backupjob.Failed, backupjob.NeedsCheck, backupjob.RecoveryNeeded:
	default:
		return false
	}
	return !(terminal(j.State) && j.ResumeRequired)
}
func activeTarget(j backupjob.Job) any {
	if terminal(j.State) {
		return nil
	}
	return j.Target
}
func storageError() error {
	return fmt.Errorf("DB 저장·조회 실패: 자격정보를 제외한 서버 로그와 요청 기록을 확인하십시오")
}
func commit(tx *sql.Tx) error {
	if tx.Commit() != nil {
		return ErrCommitUnknown
	}
	return nil
}
func event(ctx context.Context, tx *sql.Tx, job, kind string) error {
	var id [16]byte
	if _, err := rand.Read(id[:]); err != nil {
		return storageError()
	}
	_, err := tx.ExecContext(ctx, "INSERT INTO backup_job_events (event_id,job_id,event_kind,created_at_us) VALUES (?,?,?,?)", hex.EncodeToString(id[:]), job, kind, time.Now().UTC().UnixMicro())
	if err != nil {
		return storageError()
	}
	return nil
}

func (s *SQLStore) SaveTarget(ctx context.Context, t config.Target) error {
	if err := t.Validate(); err != nil {
		return err
	}
	if !key(t.Name, 128) {
		return fmt.Errorf("대상 이름이 올바르지 않습니다")
	}
	payload, err := marshal(t)
	if err != nil {
		return err
	}
	tx, err := s.beginWrite(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var existing string
	readErr := tx.QueryRowContext(ctx, "SELECT config_json FROM backup_target_versions WHERE target_name=? AND config_version=?", t.Name, t.Version).Scan(&existing)
	if readErr == nil {
		var stored config.Target
		if json.Unmarshal([]byte(existing), &stored) != nil || !reflect.DeepEqual(stored, t) {
			return ErrConflict
		}
		// Active 전환이나 재시작은 기존의 같은 버전을 다시 등록할 수 있습니다.
		return s.commitWrite(ctx, tx)
	}
	if !errors.Is(readErr, sql.ErrNoRows) {
		return storageError()
	}
	if _, err := tx.ExecContext(ctx, "INSERT INTO backup_target_versions (target_name,config_version,config_json) VALUES (?,?,?)", t.Name, t.Version, payload); err != nil {
		return storageError()
	}
	return s.commitWrite(ctx, tx)
}
func (s *SQLStore) GetTarget(ctx context.Context, name string, version int) (config.Target, error) {
	var t config.Target
	if !key(name, 128) || version < 0 {
		return t, fmt.Errorf("대상 또는 버전이 올바르지 않습니다")
	}
	query := "SELECT config_json FROM backup_target_versions WHERE target_name=? ORDER BY config_version DESC LIMIT 1"
	args := []any{name}
	if version > 0 {
		query = "SELECT config_json FROM backup_target_versions WHERE target_name=? AND config_version=?"
		args = append(args, version)
	}
	var payload string
	err := s.db.QueryRowContext(ctx, query, args...).Scan(&payload)
	if errors.Is(err, sql.ErrNoRows) {
		return t, ErrNotFound
	}
	if err != nil {
		return t, storageError()
	}
	if json.Unmarshal([]byte(payload), &t) != nil || t.Name != name || (version > 0 && t.Version != version) {
		return config.Target{}, fmt.Errorf("저장된 대상 설정의 형식이 올바르지 않습니다")
	}
	if err := t.Validate(); err != nil {
		return config.Target{}, err
	}
	return t, nil
}
func (s *SQLStore) CreateJob(ctx context.Context, j backupjob.Job) error {
	if !validJob(j) || j.State != backupjob.Queued || j.ResumeRequired {
		return fmt.Errorf("새 작업의 필수 정보 또는 초기 상태가 올바르지 않습니다")
	}
	j.Owner = s.grant.Owner
	j.Generation = s.grant.Generation
	payload, err := marshal(j)
	if err != nil {
		return err
	}
	tx, err := s.beginWrite(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	_, err = tx.ExecContext(ctx, "INSERT INTO backup_jobs (job_id,target_name,config_version,request_key,active_target,job_state,revision,job_json,updated_at_us) VALUES (?,?,?,?,?,?,1,?,?)", j.ID, j.Target, j.ConfigVersion, j.SlotKey, j.Target, string(j.State), payload, time.Now().UTC().UnixMicro())
	if err != nil {
		return storageError()
	}
	if err := event(ctx, tx, j.ID, "작업등록"); err != nil {
		return err
	}
	return s.commitWrite(ctx, tx)
}
func (s *SQLStore) SaveJob(ctx context.Context, j backupjob.Job, expected uint64) error {
	if !validJob(j) || expected < 1 || expected >= 1<<63 {
		return fmt.Errorf("작업 정보 또는 기대 버전이 올바르지 않습니다")
	}
	j.Owner = s.grant.Owner
	j.Generation = s.grant.Generation
	payload, err := marshal(j)
	if err != nil {
		return err
	}
	tx, err := s.beginWrite(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	result, err := tx.ExecContext(ctx, "UPDATE backup_jobs SET active_target=?,job_state=?,revision=revision+1,job_json=?,updated_at_us=? WHERE job_id=? AND target_name=? AND config_version=? AND request_key=? AND revision=? AND job_state NOT IN (?,?)", activeTarget(j), string(j.State), payload, time.Now().UTC().UnixMicro(), j.ID, j.Target, j.ConfigVersion, j.SlotKey, expected, string(backupjob.Complete), string(backupjob.Failed))
	if err != nil {
		return storageError()
	}
	n, err := result.RowsAffected()
	if err != nil {
		return storageError()
	}
	if n != 1 {
		return ErrConflict
	}
	if err := event(ctx, tx, j.ID, "작업갱신"); err != nil {
		return err
	}
	return s.commitWrite(ctx, tx)
}

type scanner interface{ Scan(...any) error }

func scanJob(row scanner) (JobRecord, error) {
	var r JobRecord
	var payload string
	if err := row.Scan(&payload, &r.Revision); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return r, ErrNotFound
		}
		return r, storageError()
	}
	if json.Unmarshal([]byte(payload), &r.Job) != nil || !validJob(r.Job) || r.Revision < 1 {
		return JobRecord{}, fmt.Errorf("저장된 작업의 형식이 올바르지 않습니다")
	}
	return r, nil
}
func (s *SQLStore) GetJob(ctx context.Context, id string) (JobRecord, error) {
	if !key(id, 128) {
		return JobRecord{}, fmt.Errorf("작업 식별자가 올바르지 않습니다")
	}
	r, err := scanJob(s.db.QueryRowContext(ctx, "SELECT job_json,revision FROM backup_jobs WHERE job_id=?", id))
	if err != nil {
		return JobRecord{}, err
	}
	if r.Job.ID != id {
		return JobRecord{}, storageError()
	}
	return r, nil
}
func (s *SQLStore) ListJobs(ctx context.Context, target string) ([]JobRecord, error) {
	if !key(target, 128) {
		return nil, fmt.Errorf("대상이 올바르지 않습니다")
	}
	rows, err := s.db.QueryContext(ctx, "SELECT job_json,revision FROM backup_jobs WHERE target_name=? ORDER BY job_id LIMIT 1001", target)
	if err != nil {
		return nil, storageError()
	}
	defer rows.Close()
	result := []JobRecord{}
	for rows.Next() {
		r, err := scanJob(rows)
		if err != nil {
			return nil, err
		}
		if r.Job.Target != target {
			return nil, storageError()
		}
		result = append(result, r)
		if len(result) > 1000 {
			return nil, fmt.Errorf("작업 조회 상한을 초과했습니다")
		}
	}
	if rows.Err() != nil {
		return nil, storageError()
	}
	return result, nil
}

func validBackup(b BackupRecord) bool {
	return key(b.ID, 128) && key(b.JobID, 128) && key(b.Target, 128) && key(b.VolumeID, 128) && !b.DataTime.IsZero() && key(b.State, 64) && (b.ParentID == nil || *b.ParentID == "" || key(*b.ParentID, 128))
}
func (s *SQLStore) SaveBackup(ctx context.Context, b BackupRecord, expected uint64) error {
	if !validBackup(b) || expected >= 1<<63 {
		return fmt.Errorf("백업 기록 또는 기대 버전이 올바르지 않습니다")
	}
	payload, err := marshal(b)
	if err != nil {
		return err
	}
	tx, err := s.beginWrite(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// 원본 작업과 대상이 일치하는지 확인합니다.
	var target string
	if err := tx.QueryRowContext(ctx, "SELECT target_name FROM backup_jobs WHERE job_id=?", b.JobID).Scan(&target); err != nil || target != b.Target {
		return ErrConflict
	}
	if expected == 0 {
		_, err = tx.ExecContext(ctx, "INSERT INTO backup_records (backup_id,job_id,target_name,volume_id,data_time_us,revision,record_json,updated_at_us) VALUES (?,?,?,?,?,1,?,?)", b.ID, b.JobID, b.Target, b.VolumeID, b.DataTime.UTC().UnixMicro(), payload, time.Now().UTC().UnixMicro())
		if err != nil {
			return storageError()
		}
	} else {
		result, err := tx.ExecContext(ctx, "UPDATE backup_records SET revision=revision+1,record_json=?,updated_at_us=? WHERE backup_id=? AND job_id=? AND target_name=? AND volume_id=? AND data_time_us=? AND revision=?", payload, time.Now().UTC().UnixMicro(), b.ID, b.JobID, b.Target, b.VolumeID, b.DataTime.UTC().UnixMicro(), expected)
		if err != nil {
			return storageError()
		}
		n, err := result.RowsAffected()
		if err != nil {
			return storageError()
		}
		if n != 1 {
			return ErrConflict
		}
	}
	if err := event(ctx, tx, b.JobID, "백업기록갱신"); err != nil {
		return err
	}
	return s.commitWrite(ctx, tx)
}
func (s *SQLStore) ListBackups(ctx context.Context, target string) ([]StoredBackup, error) {
	if !key(target, 128) {
		return nil, fmt.Errorf("대상이 올바르지 않습니다")
	}
	rows, err := s.db.QueryContext(ctx, "SELECT record_json,revision FROM backup_records WHERE target_name=? ORDER BY backup_id LIMIT 1001", target)
	if err != nil {
		return nil, storageError()
	}
	defer rows.Close()
	result := []StoredBackup{}
	for rows.Next() {
		var r StoredBackup
		var payload string
		if rows.Scan(&payload, &r.Revision) != nil || json.Unmarshal([]byte(payload), &r.Backup) != nil || !validBackup(r.Backup) || r.Backup.Target != target || r.Revision < 1 {
			return nil, storageError()
		}
		result = append(result, r)
		if len(result) > 1000 {
			return nil, fmt.Errorf("백업 조회 상한을 초과했습니다")
		}
	}
	if rows.Err() != nil {
		return nil, storageError()
	}
	return result, nil
}
