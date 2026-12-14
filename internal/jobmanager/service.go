package jobmanager

import (
	"context"
	"fmt"
	"reflect"
	"volume-backup-manager/internal/backupjob"
	"volume-backup-manager/internal/servicecontrol"
	"volume-backup-manager/internal/statestore"
)

// ProcessService는 주입된 제어부만 호출합니다. 운영 명령 실행기는 제공하지 않습니다.
func (m *Manager) ProcessService(ctx context.Context, id string, c servicecontrol.Controller) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if c == nil {
		return fmt.Errorf("서비스 제어부가 필요합니다")
	}
	if err := m.authority.Validate(ctx, m.grant); err != nil {
		return err
	}
	if _, ok := m.pending[id]; !ok {
		return fmt.Errorf("진행 목록에 없는 작업입니다")
	}
	r, err := m.store.GetJob(ctx, id)
	if err != nil {
		return err
	}
	j := r.Job
	save := func() error {
		if e := m.authority.Validate(ctx, m.grant); e != nil {
			m.checked[id] = false
			return e
		}
		current, e := m.store.GetJob(ctx, id)
		if e != nil {
			m.checked[id] = false
			return e
		}
		before, after := r.Job, current.Job
		before.ServiceControl = nil
		after.ServiceControl = nil
		before.Owner = ""
		after.Owner = ""
		before.Generation = 0
		after.Generation = 0
		if !reflect.DeepEqual(before, after) {
			m.checked[id] = false
			return statestore.ErrConflict
		}
		j.ServiceControl = current.Job.ServiceControl
		r.Revision = current.Revision
		if e := m.store.SaveJob(ctx, j, r.Revision); e != nil {
			m.checked[id] = false
			return e
		}
		r = statestore.JobRecord{Job: j, Revision: r.Revision + 1}
		m.pending[id] = r
		if j.State == backupjob.Complete || j.State == backupjob.Failed {
			delete(m.pending, id)
			delete(m.checked, id)
		}
		return nil
	}
	call := func(fn func(context.Context, string) error) error {
		if e := m.authority.Validate(ctx, m.grant); e != nil {
			m.checked[id] = false
			return e
		}
		if e := ctx.Err(); e != nil {
			m.checked[id] = false
			return e
		}
		return fn(ctx, j.Target)
	}
	failed := func(message string, recovery bool) error {
		if recovery {
			j.State = backupjob.RecoveryNeeded
			m.checked[id] = false
		} else {
			j.State = backupjob.Resuming
			j.FailurePending = true
		}
		if e := save(); e != nil {
			return e
		}
		return fmt.Errorf("%s", message)
	}
	switch {
	case j.State == backupjob.Checking || j.State == backupjob.Stopping:
		if !m.checked[id] {
			return fmt.Errorf("인계 작업 대조 전에는 서비스를 중지할 수 없습니다")
		}
		if j.ServiceStopRequested {
			return failed("기존 중지 요청을 대조하고 서비스 재개를 확인해야 합니다", true)
		}
		// 재개 필요와 요청 의도를 외부 제어보다 먼저 DB에 저장합니다.
		j.ResumeRequired = true
		j.ServiceStopRequested = true
		j.State = backupjob.Stopping
		if e := save(); e != nil {
			return e
		}
		if e := call(c.PrepareControl); e != nil {
			return failed("제어 대상과 DB 준비 기록을 확인해야 합니다", true)
		}
		if e := call(c.Stop); e != nil {
			return failed("서비스 종료에 실패하여 재개가 필요합니다", false)
		}
		if e := call(c.Flush); e != nil {
			return failed("쓰기 반영에 실패하여 재개가 필요합니다", false)
		}
		j, err = backupjob.Step(j, "종료와쓰기반영확인", true)
		if err != nil {
			return err
		}
		return save()
	case j.ResumeRequired && (j.State == backupjob.Resuming || j.State == backupjob.RecoveryNeeded || j.State == backupjob.NeedsCheck):
		// 인계 대조 전에도 재개만 허용합니다. 생성 단계로 자동 진행시키지는 않습니다.
		normal := j.State == backupjob.Resuming && m.checked[id]
		if e := call(c.Resume); e != nil {
			return failed("서비스 재개에 실패했습니다", true)
		}
		if e := call(c.Healthy); e != nil {
			return failed("서비스 정상 상태를 확인하지 못했습니다", true)
		}
		if e := call(c.CompleteControl); e != nil {
			return failed("재개 완료 확인에 실패했습니다", true)
		}
		if normal {
			j, err = backupjob.Step(j, "재개확인", true)
			if err != nil {
				return err
			}
		} else {
			j.ResumeRequired = false
			j.State = backupjob.NeedsCheck
			m.checked[id] = false
		}
		return save()
	default:
		return fmt.Errorf("서비스 제어를 수행할 단계가 아닙니다")
	}
}
