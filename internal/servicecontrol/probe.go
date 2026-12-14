package servicecontrol

import (
	"context"
	"fmt"
	"strings"
	"volume-backup-manager/internal/backupjob"
)

// RecordedProbe는 운영 검증용 true 명령만 허용하며 실제 제어와 같은 기록/조회 경로를 사용합니다.
func RecordedProbe(ctx context.Context, t GuestTarget, runner GuestRunner, journal ControlJournal) error {
	c, err := probeController(ctx, t, runner, journal)
	if err != nil {
		return err
	}
	return c.phase(ctx, "probe", "/usr/bin/true")
}

func probeController(ctx context.Context, t GuestTarget, runner GuestRunner, journal ControlJournal) (*JenkinsController, error) {
	if !strings.HasPrefix(t.Name, "service-validation-") || !strings.HasPrefix(t.OperationID, "service-check-") || runner == nil || journal == nil {
		return nil, fmt.Errorf("시험 전용 대상과 작업이 필요합니다")
	}
	if err := journal.Check(ctx); err != nil {
		return nil, err
	}
	record, err := journal.Load(ctx)
	if err != nil {
		return nil, err
	}
	if record == nil || record.OperationID != t.OperationID || record.Target != t.Name || record.ContainerID == "" || record.Mount != t.Mount || record.UUID != t.UUID || record.Device != t.Device || record.Generation > t.Generation || t.Generation <= 0 {
		return nil, fmt.Errorf("시험 제어 이력 불일치")
	}
	if record.Phases == nil {
		record.Phases = map[string]backupjob.ServicePhase{}
	}
	unit, hash := phaseIdentity(t.OperationID, "probe", []string{"/usr/bin/true"})
	for name, p := range record.Phases {
		if name != "probe" || p.Unit != unit || p.CommandHash != hash || (p.Status != "requested" && p.Status != "complete" && p.Status != "failed") {
			return nil, fmt.Errorf("허용되지 않은 시험 명령 이력")
		}
	}
	return &JenkinsController{target: t, runner: runner, journal: journal, record: record}, nil
}

// CleanupRecordedProbe는 완료 확인된 시험 unit만 정리합니다.
func CleanupRecordedProbe(ctx context.Context, t GuestTarget, runner GuestRunner, journal ControlJournal) error {
	c, err := probeController(ctx, t, runner, journal)
	if err != nil {
		return err
	}
	p := c.record.Phases["probe"]
	if p.Status != "complete" {
		return fmt.Errorf("시험 명령 완료 확인 전에는 정리하지 않습니다")
	}
	if err := journal.Check(ctx); err != nil {
		return err
	}
	_, err = runner.Run(ctx, "systemctl", "stop", p.Unit)
	return err
}
