package jobmanager

import (
	"context"
	"encoding/json"
	"fmt"
	"volume-backup-manager/internal/backupjob"
	"volume-backup-manager/internal/leadership"
	"volume-backup-manager/internal/servicecontrol"
)

type serviceJournal struct {
	store     JobStore
	authority leadership.Authority
	grant     leadership.Grant
	id        string
}

func (m *Manager) ServiceJournal(id string) (servicecontrol.ControlJournal, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.pending[id]; !ok {
		return nil, fmt.Errorf("인계·진행 작업에 없는 제어 요청입니다")
	}
	return &serviceJournal{store: m.store, authority: m.authority, grant: m.grant, id: id}, nil
}
func (j *serviceJournal) Check(ctx context.Context) error {
	if err := j.authority.Validate(ctx, j.grant); err != nil {
		return err
	}
	row, err := j.store.GetJob(ctx, j.id)
	if err != nil {
		return err
	}
	if !row.Job.ResumeRequired || row.Job.State == backupjob.Complete || row.Job.State == backupjob.Failed {
		return fmt.Errorf("제어가 허용된 미해결 작업이 아닙니다")
	}
	return nil
}
func cloneControl(r *backupjob.ServiceControl) *backupjob.ServiceControl {
	if r == nil {
		return nil
	}
	data, _ := json.Marshal(r)
	var result backupjob.ServiceControl
	json.Unmarshal(data, &result)
	return &result
}
func (j *serviceJournal) Load(ctx context.Context) (*backupjob.ServiceControl, error) {
	if err := j.Check(ctx); err != nil {
		return nil, err
	}
	row, err := j.store.GetJob(ctx, j.id)
	if err != nil {
		return nil, err
	}
	return cloneControl(row.Job.ServiceControl), nil
}
func (j *serviceJournal) Save(ctx context.Context, r *backupjob.ServiceControl) error {
	if err := j.Check(ctx); err != nil {
		return err
	}
	row, err := j.store.GetJob(ctx, j.id)
	if err != nil {
		return err
	}
	if r == nil || r.OperationID != j.id || r.Target != row.Job.Target || r.ContainerID == "" || r.Generation != j.grant.Generation {
		return fmt.Errorf("제어 이력의 작업·대상·세대 불일치")
	}
	old := row.Job.ServiceControl
	if old != nil {
		if old.OperationID != r.OperationID || old.Target != r.Target || old.ContainerID != r.ContainerID || old.Mount != r.Mount || old.UUID != r.UUID || old.Device != r.Device {
			return fmt.Errorf("기존 제어 대상 변경 금지")
		}
		for name, phase := range old.Phases {
			next, ok := r.Phases[name]
			if !ok || phase.Unit != next.Unit || phase.CommandHash != next.CommandHash || (phase.Status != "requested" && phase.Status != next.Status) {
				return fmt.Errorf("기존 제어 요청을 삭제하거나 초기화할 수 없습니다")
			}
		}
	}
	for _, p := range r.Phases {
		if p.Unit == "" || p.CommandHash == "" || (p.Status != "requested" && p.Status != "complete" && p.Status != "failed") {
			return fmt.Errorf("제어 단계 형식 오류")
		}
	}
	row.Job.ServiceControl = cloneControl(r)
	row.Job.ServiceControl.Generation = j.grant.Generation
	if err := j.authority.Validate(ctx, j.grant); err != nil {
		return err
	}
	return j.store.SaveJob(ctx, row.Job, row.Revision)
}
