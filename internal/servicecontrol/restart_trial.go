package servicecontrol

import (
	"context"
	"fmt"
	"strings"
)

// CleanupRestartTrial는 정상 재개 확인된 시험의 stop/start 단발 서비스만 정리합니다.
func CleanupRestartTrial(ctx context.Context, t GuestTarget, r GuestRunner, j ControlJournal) error {
	if !strings.HasPrefix(t.Name, "restart-validation-") || !strings.HasPrefix(t.OperationID, "restart-check-") {
		return fmt.Errorf("재개 시험 전용 식별자가 필요합니다")
	}
	c, err := NewJenkinsController(t, r, j)
	if err != nil {
		return err
	}
	if err = c.Healthy(ctx, t.Name); err != nil {
		return err
	}
	if c.record == nil {
		return fmt.Errorf("시험 제어 기록 누락")
	}
	for name, p := range c.record.Phases {
		if (name != "stop" && name != "start") || p.Status != "complete" {
			return fmt.Errorf("종료·시작 외 단계 또는 미해결 단계는 정리하지 않습니다")
		}
	}
	for _, name := range []string{"stop", "start"} {
		if p, ok := c.record.Phases[name]; ok {
			if err = j.Check(ctx); err != nil {
				return err
			}
			data, err := r.Run(ctx, "systemctl", "show", p.Unit, "--property=LoadState")
			if err != nil {
				return err
			}
			state := strings.TrimSpace(string(data))
			if state == "LoadState=not-found" {
				continue
			}
			if state != "LoadState=loaded" {
				return fmt.Errorf("시험 단발 서비스 상태 대조 필요")
			}
			if _, err = r.Run(ctx, "systemctl", "stop", p.Unit); err != nil {
				return err
			}
		}
	}
	return nil
}
