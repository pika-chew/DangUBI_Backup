package jobmanager

import (
	"context"
	"fmt"
	"volume-backup-manager/internal/backupjob"
	"volume-backup-manager/internal/statestore"
)

func (m *Manager) AdoptManual(ctx context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.authority.Validate(ctx, m.grant); err != nil {
		return err
	}
	row, err := m.store.GetJob(ctx, id)
	if err != nil {
		return err
	}
	j := row.Job
	if !j.Manual || j.Hold || j.State != backupjob.Queued || j.SlotKey != "manual-"+j.ID || j.ResumeRequired || j.ServiceStopRequested || j.ServiceControl != nil || j.SnapshotRequested || j.BackupRequested || j.SnapshotID != "" || j.BackupID != "" || j.CinderIncremental {
		return fmt.Errorf("실행 전 대기 수동 요청이 아닙니다")
	}
	if err = m.store.SaveJob(ctx, j, row.Revision); err != nil {
		return err
	}
	m.pending[id] = statestore.JobRecord{Job: j, Revision: row.Revision + 1}
	m.checked[id] = true
	return nil
}
