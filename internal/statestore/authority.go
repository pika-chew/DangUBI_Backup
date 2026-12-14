package statestore

import (
	"context"
	"database/sql"
	"fmt"
	"volume-backup-manager/internal/leadership"
)

// WithAuthority는 현재 권한을 검증하고 DB의 세대를 전진시킵니다. 전용 DB만 변경합니다.
// 반환 저장소와 원본은 같은 연결 풀을 공유하므로 연결 종료는 최상위 소유자가 한 번 수행합니다.
func (s *SQLStore) WithAuthority(ctx context.Context, a leadership.Authority, g leadership.Grant) (*SQLStore, error) {
	if a == nil || g.Generation <= 0 || !key(g.Owner, 255) {
		return nil, leadership.ErrNotLeader
	}
	if err := a.Validate(ctx, g); err != nil {
		return nil, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, storageError()
	}
	defer tx.Rollback()
	result, err := tx.ExecContext(ctx, "UPDATE backup_leadership SET owner=?,generation=?,revision=revision+1 WHERE singleton_id=1 AND (generation<? OR (generation=? AND owner=?))", g.Owner, g.Generation, g.Generation, g.Generation, g.Owner)
	if err != nil {
		return nil, storageError()
	}
	n, err := result.RowsAffected()
	if err != nil {
		return nil, storageError()
	}
	if n != 1 {
		return nil, leadership.ErrNotLeader
	}
	if err := a.Validate(ctx, g); err != nil {
		return nil, err
	}
	if err := commit(tx); err != nil {
		return nil, err
	}
	return &SQLStore{db: s.db, authority: a, grant: g}, nil
}
func (s *SQLStore) checkAuthority(ctx context.Context) error {
	if s.authority == nil || s.grant.Generation <= 0 {
		return leadership.ErrNotLeader
	}
	return s.authority.Validate(ctx, s.grant)
}
func (s *SQLStore) beginWrite(ctx context.Context) (*sql.Tx, error) {
	if err := s.checkAuthority(ctx); err != nil {
		return nil, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, storageError()
	}
	// 실제 행을 갱신해 새 세대 활성화와 저장 트랜잭션의 충돌을 감지하게 합니다.
	result, err := tx.ExecContext(ctx, "UPDATE backup_leadership SET revision=revision+1 WHERE singleton_id=1 AND owner=? AND generation=?", s.grant.Owner, s.grant.Generation)
	if err != nil {
		tx.Rollback()
		return nil, storageError()
	}
	n, err := result.RowsAffected()
	if err != nil {
		tx.Rollback()
		return nil, storageError()
	}
	if n != 1 {
		tx.Rollback()
		return nil, leadership.ErrNotLeader
	}
	return tx, nil
}
func (s *SQLStore) commitWrite(ctx context.Context, tx *sql.Tx) error {
	if err := s.checkAuthority(ctx); err != nil {
		return err
	}
	return commit(tx)
}

// ListUnresolvedJobs는 설정에서 제거된 대상의 미해결 작업도 인계 목록에 포함합니다.
func (s *SQLStore) ListUnresolvedJobs(ctx context.Context) ([]JobRecord, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT job_json,revision FROM backup_jobs WHERE active_target IS NOT NULL ORDER BY job_id LIMIT 1001")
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
		if terminal(r.Job.State) {
			return nil, fmt.Errorf("미해결 표식과 작업 상태가 일치하지 않습니다")
		}
		result = append(result, r)
		if len(result) > 1000 {
			return nil, fmt.Errorf("미해결 작업 조회 상한을 초과했습니다")
		}
	}
	if rows.Err() != nil {
		return nil, storageError()
	}
	return result, nil
}
