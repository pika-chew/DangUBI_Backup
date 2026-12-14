package jobmanager

import (
	"context"
	"fmt"
	"volume-backup-manager/internal/backupjob"
	"volume-backup-manager/internal/cinder"
	"volume-backup-manager/internal/statestore"
)

type CinderAPI interface {
	cinder.Client
	cinder.Reader
}
type CinderRequest struct {
	VolumeID    string
	Incremental bool
}

// ProcessCinder는 한 번의 생성 또는 조회만 수행합니다. 서비스 종료·재개 단계는 호출하지 않습니다.
func (m *Manager) ProcessCinder(ctx context.Context, id string, api CinderAPI, q CinderRequest) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if api == nil || q.VolumeID == "" {
		return fmt.Errorf("Cinder 연결과 원본 볼륨이 필요합니다")
	}
	if err := m.authority.Validate(ctx, m.grant); err != nil {
		return err
	}
	if _, ok := m.pending[id]; !ok || !m.checked[id] {
		return fmt.Errorf("미해결 작업의 실제 상태 대조가 필요합니다")
	}
	r, err := m.store.GetJob(ctx, id)
	if err != nil {
		return err
	}
	j := r.Job
	save := func() error {
		// 저장 또는 권한 확인이 실패하면 이 프로세스에서도 재생성을 막습니다.
		if err := m.authority.Validate(ctx, m.grant); err != nil {
			m.checked[id] = false
			return err
		}
		if err := m.store.SaveJob(ctx, j, r.Revision); err != nil {
			m.checked[id] = false
			return err
		}
		r = statestore.JobRecord{Job: j, Revision: r.Revision + 1}
		m.pending[id] = r
		if j.State == backupjob.NeedsCheck {
			m.checked[id] = false
		}
		return nil
	}
	unknown := func(cause error) error {
		j.State = backupjob.NeedsCheck
		if e := save(); e != nil {
			return e
		}
		return cause
	}
	if j.State != backupjob.Snapshotting && j.State != backupjob.BackingUp {
		return fmt.Errorf("Cinder 처리 단계가 아닙니다")
	}
	if j.CinderVolumeID != "" && (j.CinderVolumeID != q.VolumeID || j.CinderIncremental != q.Incremental) {
		return fmt.Errorf("작업에 고정된 원본 또는 방식을 변경할 수 없습니다")
	}
	if j.CinderVolumeID == "" {
		j.CinderVolumeID = q.VolumeID
		j.CinderIncremental = q.Incremental
		if err := save(); err != nil {
			return err
		}
	}
	switch j.State {
	case backupjob.Snapshotting:
		if !j.ResumeRequired {
			return fmt.Errorf("DB에 저장된 서비스 재개 필요 표시가 있어야 합니다")
		}
		if j.SnapshotID == "" {
			if j.SnapshotRequested {
				return unknown(fmt.Errorf("기존 스냅샷 요청을 대조해야 합니다"))
			}
			j.SnapshotRequested = true
			if err := save(); err != nil {
				return err
			}
			if err := m.authority.Validate(ctx, m.grant); err != nil {
				m.checked[id] = false
				return err
			}
			resource, e := api.CreateSnapshot(ctx, q.VolumeID, j.ID)
			if e != nil {
				return unknown(e)
			}
			if resource == "" {
				return unknown(fmt.Errorf("스냅샷 ID가 없습니다"))
			}
			j.SnapshotID = resource
			return save()
		}
		snapshot, e := api.GetSnapshot(ctx, j.SnapshotID)
		if e != nil {
			return e
		}
		if snapshot.ID != j.SnapshotID || snapshot.VolumeID != q.VolumeID {
			return unknown(fmt.Errorf("스냅샷 원본이 일치하지 않습니다"))
		}
		switch snapshot.Status {
		case "creating":
			return m.authority.Validate(ctx, m.grant)
		case "available":
			j, e = backupjob.Step(j, "스냅샷완료", true)
		case "error":
			j, e = backupjob.Step(j, "실패", true)
		default:
			return unknown(fmt.Errorf("스냅샷 상태를 대조해야 합니다"))
		}
		if e != nil {
			return e
		}
		return save()
	case backupjob.BackingUp:
		if j.ResumeRequired || j.SnapshotID == "" {
			return fmt.Errorf("서비스 재개와 스냅샷 ID가 필요합니다")
		}
		if j.BackupID == "" {
			if j.BackupRequested {
				return unknown(fmt.Errorf("기존 백업 요청을 대조해야 합니다"))
			}
			snapshot, e := api.GetSnapshot(ctx, j.SnapshotID)
			if e != nil {
				return e
			}
			if snapshot.ID != j.SnapshotID || snapshot.VolumeID != q.VolumeID || snapshot.Status != "available" {
				return unknown(fmt.Errorf("백업 원본을 확인해야 합니다"))
			}
			j.BackupRequested = true
			if err := save(); err != nil {
				return err
			}
			if err := m.authority.Validate(ctx, m.grant); err != nil {
				m.checked[id] = false
				return err
			}
			resource, e := api.CreateBackup(ctx, q.VolumeID, j.SnapshotID, q.Incremental, j.ID)
			if e != nil {
				return unknown(e)
			}
			if resource == "" {
				return unknown(fmt.Errorf("백업 ID가 없습니다"))
			}
			j.BackupID = resource
			return save()
		}
		b, e := api.GetBackup(ctx, j.BackupID)
		if e != nil {
			return e
		}
		if b.ID != j.BackupID || b.VolumeID != q.VolumeID || b.SnapshotID == nil || *b.SnapshotID != j.SnapshotID || b.IsIncremental == nil || *b.IsIncremental != q.Incremental {
			return unknown(fmt.Errorf("백업 원본 또는 방식을 확인해야 합니다"))
		}
		switch b.Status {
		case "creating":
			return m.authority.Validate(ctx, m.grant)
		case "available":
			j, e = backupjob.Step(j, "생성완료", true)
			if e != nil {
				return e
			}
			return save()
		default:
			return unknown(fmt.Errorf("백업 종료 상태와 원본 상태를 확인해야 합니다"))
		}
	default:
		return fmt.Errorf("Cinder 처리를 실행할 수 있는 단계가 아닙니다")
	}
}
