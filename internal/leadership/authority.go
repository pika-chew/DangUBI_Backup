// Package leadership은 etcd 연결에 필요한 실행 권한 규약을 정의합니다.
package leadership

import "context"

type Grant struct {
	Owner      string
	Generation int64
}
type Authority interface {
	Acquire(context.Context) (Grant, error)
	Validate(context.Context, Grant) error
	Release(context.Context, Grant) error
}
