package backupjob

import (
	"context"
	"volume-backup-manager/internal/leadership"
)

// AuthorizedStep은 권한 조회가 성공해야 상태를 진행합니다. 외부 자원 변경은 수행하지 않습니다.
func AuthorizedStep(ctx context.Context, a leadership.Authority, g leadership.Grant, j Job, event string) (Job, error) {
	if a == nil {
		return j, leadership.ErrNotLeader
	}
	if err := a.Validate(ctx, g); err != nil {
		return j, err
	}
	return Step(j, event, true)
}
