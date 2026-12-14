package coordinator

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"testing"
	"time"
	"volume-backup-manager/internal/leadership"
)

type fakeAuthority struct {
	lost     chan struct{}
	releases int
	valid    bool
}

func (a *fakeAuthority) Acquire(context.Context) (leadership.Grant, error) {
	a.valid = true
	return leadership.Grant{Owner: "test", Generation: 10}, nil
}
func (a *fakeAuthority) Validate(context.Context, leadership.Grant) error {
	if !a.valid {
		return leadership.ErrNotLeader
	}
	return nil
}
func (a *fakeAuthority) Release(context.Context, leadership.Grant) error {
	a.valid = false
	a.releases++
	return nil
}
func (a *fakeAuthority) Done() <-chan struct{} { return a.lost }
func TestCoordinatorStopsAndReleasesOnCancellation(t *testing.T) {
	a := &fakeAuthority{lost: make(chan struct{})}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	states := []string{}
	e := Run(ctx, a, time.Hour, func(context.Context, leadership.Grant) error { return nil }, func(context.Context, leadership.Grant) error { t.Fatal("불필요한 검사"); return nil }, func(s string, _ int64) {
		states = append(states, s)
		if s == "Active" {
			cancel()
		}
	})
	if e != nil || a.releases != 1 || a.valid || !reflect.DeepEqual(states, []string{"대기", "Active", "중지"}) {
		t.Fatal(states, e)
	}
}
func TestCoordinatorDoesNotBecomeActiveOnStorageFailure(t *testing.T) {
	a := &fakeAuthority{lost: make(chan struct{})}
	states := []string{}
	e := Run(context.Background(), a, time.Hour, func(context.Context, leadership.Grant) error { return fmt.Errorf("세대 등록 실패") }, func(context.Context, leadership.Grant) error { return nil }, func(s string, _ int64) { states = append(states, s) })
	if e == nil || a.releases != 1 || !reflect.DeepEqual(states, []string{"대기", "중지"}) {
		t.Fatal(states, e)
	}
}
func TestCoordinatorLosesAuthorityAndStops(t *testing.T) {
	a := &fakeAuthority{lost: make(chan struct{})}
	e := Run(context.Background(), a, time.Hour, func(context.Context, leadership.Grant) error { return nil }, func(context.Context, leadership.Grant) error { return nil }, func(s string, _ int64) {
		if s == "Active" {
			close(a.lost)
		}
	})
	if !errors.Is(e, leadership.ErrNotLeader) || a.releases != 1 {
		t.Fatal(e)
	}
}
func TestCoordinatorStorageCheckFailureReleasesAuthority(t *testing.T) {
	a := &fakeAuthority{lost: make(chan struct{})}
	checks := 0
	e := Run(context.Background(), a, time.Nanosecond, func(context.Context, leadership.Grant) error { return nil }, func(context.Context, leadership.Grant) error { checks++; return fmt.Errorf("DB 조회 실패") }, func(string, int64) {})
	if e == nil || checks != 1 || a.releases != 1 {
		t.Fatal(e)
	}
}
