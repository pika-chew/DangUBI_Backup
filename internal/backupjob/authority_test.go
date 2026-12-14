package backupjob

import (
	"context"
	"testing"
	"volume-backup-manager/internal/leadership"
)

type mockAuthority struct{ valid bool }

func (m mockAuthority) Acquire(context.Context) (leadership.Grant, error) {
	return leadership.Grant{}, nil
}
func (m mockAuthority) Release(context.Context, leadership.Grant) error { return nil }
func (m mockAuthority) Validate(context.Context, leadership.Grant) error {
	if m.valid {
		return nil
	}
	return leadership.ErrNotLeader
}
func TestAuthorizedStepRequiresCurrentAuthority(t *testing.T) {
	j := Job{State: Queued}
	for _, a := range []leadership.Authority{nil, mockAuthority{}} {
		got, err := AuthorizedStep(context.Background(), a, leadership.Grant{}, j, "시작")
		if err == nil || got.State != Queued {
			t.Fatal("권한 없이 단계 진행")
		}
	}
	got, err := AuthorizedStep(context.Background(), mockAuthority{valid: true}, leadership.Grant{}, j, "시작")
	if err != nil || got.State != Checking {
		t.Fatal("권한 확인 후 단계 진행 실패")
	}
}
