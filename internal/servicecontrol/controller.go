// Package servicecontrol은 서비스 종료·재개 규약을 정의합니다.
package servicecontrol

import "context"

type Controller interface {
	// 요청 전에 관리기 DB에 기록하고, 기존 요청은 결과 대조 없이 반복하지 않습니다.
	// VM 내부의 독립 재개 감시기나 자동 복구 타이머는 사용하지 않습니다.
	PrepareControl(context.Context, string) error
	Stop(context.Context, string) error
	Flush(context.Context, string) error
	Resume(context.Context, string) error
	Healthy(context.Context, string) error
	CompleteControl(context.Context, string) error
}
