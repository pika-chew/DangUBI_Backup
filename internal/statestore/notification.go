package statestore

import (
	"context"
	"fmt"
	"time"
)

// SetNotification는 종료 작업에서도 알림 상태만 CAS로 갱신하며 백업 상태를 변경하지 않습니다.
func (s *SQLStore) SetNotification(ctx context.Context, id, kind, state string, expected uint64) error {
	if kind != "start" && kind != "success" && kind != "failure" && kind != "attention" && kind != "cleanup" {
		return fmt.Errorf("알림 종류 오류")
	}
	if state != "sending" && state != "sent" && state != "unknown" {
		return fmt.Errorf("알림 처리 상태 오류")
	}
	row, err := s.GetJob(ctx, id)
	if err != nil {
		return err
	}
	if row.Revision != expected {
		return ErrConflict
	}
	if row.Job.Notifications == nil {
		row.Job.Notifications = map[string]string{}
	}
	old := row.Job.Notifications[kind]
	if (state == "sending" && old != "") || (state != "sending" && old != "sending") {
		return ErrConflict
	}
	row.Job.Notifications[kind] = state
	payload, err := marshal(row.Job)
	if err != nil {
		return err
	}
	tx, err := s.beginWrite(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	result, err := tx.ExecContext(ctx, "UPDATE backup_jobs SET job_json=?,revision=revision+1,updated_at_us=? WHERE job_id=? AND revision=?", payload, time.Now().UTC().UnixMicro(), id, expected)
	if err != nil {
		return storageError()
	}
	n, err := result.RowsAffected()
	if err != nil || n != 1 {
		return ErrConflict
	}
	return s.commitWrite(ctx, tx)
}
