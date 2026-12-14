// Package coordinator는 실행 권한과 저장소 준비 상태만 유지합니다. 백업을 실행하지 않습니다.
package coordinator

import (
	"context"
	"fmt"
	"time"
	"volume-backup-manager/internal/leadership"
)

type Authority interface {
	leadership.Authority
	Done() <-chan struct{}
}

// Run은 권한·저장소 검사 실패 시 종료합니다. 후속 재시작은 운영 실행 방식에서 결정합니다.
func Run(ctx context.Context, a Authority, interval time.Duration, activate func(context.Context, leadership.Grant) error, check func(context.Context, leadership.Grant) error, state func(string, int64)) (err error) {
	if a == nil || interval <= 0 || activate == nil || check == nil || state == nil {
		return fmt.Errorf("상주 권한 실행 설정이 올바르지 않습니다")
	}
	state("대기", 0)
	grant, err := a.Acquire(ctx)
	if err != nil {
		if ctx.Err() != nil {
			return nil
		}
		return err
	}
	defer func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if e := a.Release(cleanup, grant); e != nil && err == nil {
			err = fmt.Errorf("종료 후 권한 반납 확인이 필요합니다")
		}
		state("중지", grant.Generation)
	}()
	if err := activate(ctx, grant); err != nil {
		return err
	}
	if err := a.Validate(ctx, grant); err != nil {
		return err
	}
	state("Active", grant.Generation)
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-a.Done():
			return leadership.ErrNotLeader
		case <-ticker.C:
			if err := a.Validate(ctx, grant); err != nil {
				return err
			}
			if err := check(ctx, grant); err != nil {
				return err
			}
			if err := a.Validate(ctx, grant); err != nil {
				return err
			}
		}
	}
}
