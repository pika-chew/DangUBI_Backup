package jobmanager

import (
	"context"
	"fmt"
	"reflect"
	"time"
	"volume-backup-manager/internal/backupjob"
	"volume-backup-manager/internal/cinder"
	"volume-backup-manager/internal/statestore"
)

const MetadataVerified = "메타데이터검증완료·복구미검증"
const MetadataRejected = "메타데이터검증실패·복구미검증"

type BackupHistory interface {
	SaveBackup(context.Context, statestore.BackupRecord, uint64) error
	ListBackups(context.Context, string) ([]statestore.StoredBackup, error)
}

func cinderTime(s string) (time.Time, error) {
	for _, layout := range []string{time.RFC3339Nano, "2006-01-02T15:04:05.999999999"} {
		if t, e := time.Parse(layout, s); e == nil && !t.IsZero() {
			return t.UTC(), nil
		}
	}
	return time.Time{}, fmt.Errorf("백업 데이터 시점을 확인해야 합니다")
}

// VerifyCinderMetadata는 내용 복원·체크섬 검증을 수행하지 않습니다.
// 백업 이력을 먼저 저장하고 작업을 완료하여 이력 없는 완료 확정을 피합니다.
func (m *Manager) VerifyCinderMetadata(ctx context.Context, id string, api cinder.Reader) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	history, ok := m.store.(BackupHistory)
	if !ok || api == nil {
		return fmt.Errorf("백업 이력 저장소와 Cinder 조회 연결이 필요합니다")
	}
	if err := m.authority.Validate(ctx, m.grant); err != nil {
		return err
	}
	if _, ok := m.pending[id]; !ok || !m.checked[id] {
		return fmt.Errorf("작업 인계 대조가 필요합니다")
	}
	r, err := m.store.GetJob(ctx, id)
	if err != nil {
		return err
	}
	j := r.Job
	if j.State != backupjob.Verifying || j.ResumeRequired || j.CinderVolumeID == "" || j.SnapshotID == "" || j.BackupID == "" {
		return fmt.Errorf("서비스 재개와 검증 단계의 자원 ID 확인이 필요합니다")
	}
	// 이후 실패는 대조 전 후속 진행을 허용하지 않습니다.
	m.checked[id] = false
	b, err := api.GetBackup(ctx, j.BackupID)
	if err != nil {
		return err
	}
	snapshot, err := api.GetSnapshot(ctx, j.SnapshotID)
	if err != nil {
		return err
	}
	volume, err := api.GetVolume(ctx, j.CinderVolumeID)
	if err != nil {
		return err
	}
	dataTime, err := cinderTime(b.DataTimestamp)
	if err != nil {
		return err
	}
	snapshotTime, err := cinderTime(snapshot.CreatedAt)
	if err != nil {
		return err
	}
	passed := b.ID == j.BackupID && b.VolumeID == j.CinderVolumeID && b.SnapshotID != nil && *b.SnapshotID == j.SnapshotID && b.IsIncremental != nil && *b.IsIncremental == j.CinderIncremental && b.Status == "available" && snapshot.ID == j.SnapshotID && snapshot.VolumeID == j.CinderVolumeID && snapshot.Status == "available" && dataTime.Equal(snapshotTime) && volume.ID == j.CinderVolumeID && (volume.Status == "available" || volume.Status == "in-use")
	verification := MetadataRejected
	if passed {
		verification = MetadataVerified
	}
	record := statestore.BackupRecord{ID: j.BackupID, JobID: j.ID, Target: j.Target, VolumeID: j.CinderVolumeID, SnapshotID: j.SnapshotID, DataTime: dataTime, State: b.Status, Incremental: b.IsIncremental, ParentID: b.ParentID, Verification: verification}
	if passed {
		record.SnapshotCleanup = "pending"
	}
	rows, err := history.ListBackups(ctx, j.Target)
	if err != nil {
		return err
	}
	found := false
	for _, row := range rows {
		if row.Backup.ID != record.ID {
			continue
		}
		if found || !reflect.DeepEqual(row.Backup, record) {
			return statestore.ErrConflict
		}
		found = true
	}
	if err := m.authority.Validate(ctx, m.grant); err != nil {
		return err
	}
	if !found {
		if err := history.SaveBackup(ctx, record, 0); err != nil {
			return err
		}
	}
	if passed {
		j, err = backupjob.Step(j, "검증완료", true)
		if err != nil {
			return err
		}
	} else {
		j.State = backupjob.NeedsCheck
	}
	if err := m.authority.Validate(ctx, m.grant); err != nil {
		return err
	}
	if err := m.store.SaveJob(ctx, j, r.Revision); err != nil {
		return err
	}
	if passed {
		delete(m.pending, id)
		delete(m.checked, id)
	} else {
		m.pending[id] = statestore.JobRecord{Job: j, Revision: r.Revision + 1}
		return fmt.Errorf("메타데이터 검증 실패: 기존 백업 정리는 허용하지 않습니다")
	}
	return nil
}
