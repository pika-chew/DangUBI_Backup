package jobmanager

import (
	"context"
	"fmt"
	"volume-backup-manager/internal/backupjob"
	"volume-backup-manager/internal/cinder"
	"volume-backup-manager/internal/statestore"
)

type CinderHandover struct {
	State          backupjob.State
	VolumeStatus   string
	SnapshotStatus string
	BackupStatus   string
	Reason         string
}

// InspectCinder는 저장된 ID만 조회하여 인계 상태를 저장합니다.
// serviceReady는 별도 서비스 제어부에서 실제 정상 상태를 확인한 결과여야 합니다.
// ID 없는 요청은 미접수로 단정하거나 다시 생성하지 않습니다.
func (m *Manager) InspectCinder(ctx context.Context, id string, api cinder.Reader, serviceReady bool) (CinderHandover, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var result CinderHandover
	if api == nil {
		return result, fmt.Errorf("Cinder 조회 연결이 필요합니다")
	}
	if err := m.authority.Validate(ctx, m.grant); err != nil {
		return result, err
	}
	if _, ok := m.pending[id]; !ok {
		return result, fmt.Errorf("인계 목록에 없는 작업입니다")
	}
	// 조회 실패도 인계 대조 완료로 인정하지 않습니다.
	m.checked[id] = false
	r, err := m.store.GetJob(ctx, id)
	if err != nil {
		return result, err
	}
	j := r.Job
	if j.CinderVolumeID == "" {
		return result, fmt.Errorf("작업에 고정된 원본 볼륨이 없습니다")
	}
	volume, err := api.GetVolume(ctx, j.CinderVolumeID)
	if err != nil {
		return result, err
	}
	result.VolumeStatus = volume.Status
	next := backupjob.NeedsCheck
	reason := "접수 여부 또는 진행 상태를 확인해야 합니다"
	canContinue := false
	identityOK := volume.ID == j.CinderVolumeID
	var snapshot cinder.Snapshot
	var backup cinder.Backup
	if j.SnapshotID != "" {
		snapshot, err = api.GetSnapshot(ctx, j.SnapshotID)
		if err != nil {
			return result, err
		}
		result.SnapshotStatus = snapshot.Status
		identityOK = identityOK && snapshot.ID == j.SnapshotID && snapshot.VolumeID == j.CinderVolumeID
	}
	if j.BackupID != "" {
		backup, err = api.GetBackup(ctx, j.BackupID)
		if err != nil {
			return result, err
		}
		result.BackupStatus = backup.Status
		identityOK = identityOK && backup.ID == j.BackupID && backup.VolumeID == j.CinderVolumeID && j.SnapshotID != "" && backup.SnapshotID != nil && *backup.SnapshotID == j.SnapshotID && backup.IsIncremental != nil && *backup.IsIncremental == j.CinderIncremental
	}
	switch {
	case j.ResumeRequired && !serviceReady:
		next = backupjob.RecoveryNeeded
		reason = "제어 해제와 서비스 재개를 먼저 확인해야 합니다"
		if identityOK && (volume.Status == "available" || volume.Status == "in-use") && snapshot.Status == "available" && j.BackupID == "" && !j.BackupRequested {
			next = backupjob.Resuming
			canContinue = true
		}
	case !identityOK:
		reason = "저장된 자원의 원본 또는 백업 방식이 일치하지 않습니다"
	case volume.Status != "available" && volume.Status != "in-use":
		reason = "원본 볼륨 상태를 확인해야 합니다"
	case !serviceReady:
		reason = "서비스 정상 상태를 확인해야 합니다"
	case j.BackupID != "" && backup.Status == "creating":
		next = backupjob.BackingUp
		canContinue = true
		reason = "기존 백업 ID의 상태 조회만 계속합니다"
	case j.BackupID != "" && backup.Status == "available":
		next = backupjob.Verifying
		canContinue = true
		reason = "백업 생성은 완료됐으며 별도 검증이 필요합니다"
	case j.BackupRequested && j.BackupID == "":
		reason = "백업 요청 ID가 없어 접수 여부 대조가 필요합니다"
	case j.SnapshotRequested && j.SnapshotID == "":
		reason = "스냅샷 요청 ID가 없어 접수 여부 대조가 필요합니다"
	default:
		reason = "자원 종료 상태와 후속 처리의 별도 확인이 필요합니다"
	}
	j.State = next
	if serviceReady {
		j.ResumeRequired = false
	}
	if err := m.authority.Validate(ctx, m.grant); err != nil {
		return result, err
	}
	if err := m.store.SaveJob(ctx, j, r.Revision); err != nil {
		return result, err
	}
	m.pending[id] = statestore.JobRecord{Job: j, Revision: r.Revision + 1}
	m.checked[id] = canContinue
	result.State = next
	result.Reason = reason
	return result, nil
}
