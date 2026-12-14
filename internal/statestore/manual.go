package statestore

import (
	"context"
	"fmt"
	"reflect"
	"time"
	"volume-backup-manager/internal/backupjob"
	"volume-backup-manager/internal/config"
)

// QueueManual는 외부 동작 없이 대기 작업만 등록합니다. 실행 권한은 Active가 별도로 확보합니다.
func (s *SQLStore) QueueManual(ctx context.Context, t config.Target, id string) error {
	if !key(id, 128) || t.Validate() != nil || t.Ready() != nil {
		return fmt.Errorf("수동 실행 대상 설정이 미완성입니다")
	}
	saved, err := s.GetTarget(ctx, t.Name, t.Version)
	if err != nil {
		return err
	}
	if !reflect.DeepEqual(saved, t) {
		return fmt.Errorf("Active에 등록된 설정 버전과 다릅니다")
	}
	j := backupjob.Job{ID: id, Target: t.Name, ConfigVersion: t.Version, SlotKey: "manual-" + id, State: backupjob.Queued, Manual: true, CinderVolumeID: t.VolumeID}
	j.CreatedAtUnix = time.Now().Unix()
	payload, err := marshal(j)
	if err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return storageError()
	}
	defer tx.Rollback()
	_, err = tx.ExecContext(ctx, "INSERT INTO backup_jobs (job_id,target_name,config_version,request_key,active_target,job_state,revision,job_json,updated_at_us) VALUES (?,?,?,?,?,?,1,?,?)", j.ID, j.Target, j.ConfigVersion, j.SlotKey, j.Target, string(j.State), payload, time.Now().UTC().UnixMicro())
	if err != nil {
		return fmt.Errorf("대상의 진행·미해결 작업 또는 동일 요청이 이미 존재하거나 등록에 실패했습니다")
	}
	if err = event(ctx, tx, j.ID, "수동요청"); err != nil {
		return err
	}
	return commit(tx)
}
