package servicecontrol

import (
	"context"
	"testing"
)

type readonlyRunner struct {
	inner   GuestRunner
	queries int
	t       *testing.T
}

func (r *readonlyRunner) Run(ctx context.Context, args ...string) ([]byte, error) {
	if args[0] != "findmnt" && !(args[0] == "docker" && len(args) > 1 && args[1] == "inspect") {
		r.t.Fatal("조회 도구의 변경 명령")
	}
	r.queries++
	return r.inner.Run(ctx, args...)
}
func TestGuestInspectionOnlyReadsAndChecksIdentity(t *testing.T) {
	c, g, _ := prepared(t)
	r := &readonlyRunner{inner: g, t: t}
	result, e := InspectGuest(context.Background(), c.target, r)
	if e != nil || !result.Matches || !result.Running || result.Health != "healthy" || r.queries != 2 || len(g.requests) != 0 {
		t.Fatal(result, e)
	}
	g.uuid = "other"
	if _, e := InspectGuest(context.Background(), c.target, r); e == nil {
		t.Fatal("다른 UUID를 정상 조회로 출력")
	}
}
