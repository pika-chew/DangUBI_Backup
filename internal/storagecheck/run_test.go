package storagecheck

import (
	"context"
	"fmt"
	"testing"
	"volume-backup-manager/internal/backupjob"
	"volume-backup-manager/internal/config"
	"volume-backup-manager/internal/leadership"
	"volume-backup-manager/internal/statestore"
)

type authority struct {
	active   bool
	releases int
}

func (a *authority) Acquire(context.Context) (leadership.Grant, error) {
	a.active = true
	return leadership.Grant{Owner: "test", Generation: 5}, nil
}
func (a *authority) Validate(context.Context, leadership.Grant) error {
	if !a.active {
		return leadership.ErrNotLeader
	}
	return nil
}
func (a *authority) Release(context.Context, leadership.Grant) error {
	a.active = false
	a.releases++
	return nil
}

type store struct {
	a       *authority
	target  config.Target
	job     statestore.JobRecord
	creates int
	fail    bool
}

func (s *store) SaveTarget(_ context.Context, t config.Target) error {
	if !s.a.active {
		return leadership.ErrNotLeader
	}
	s.target = t
	return nil
}
func (s *store) CreateJob(_ context.Context, j backupjob.Job) error {
	s.creates++
	if s.fail {
		return fmt.Errorf("저장 실패")
	}
	j.Owner = "test"
	j.Generation = 5
	s.job = statestore.JobRecord{Job: j, Revision: 1}
	return nil
}
func (s *store) SaveJob(_ context.Context, j backupjob.Job, revision uint64) error {
	if s.job.Revision != revision {
		return statestore.ErrConflict
	}
	s.job = statestore.JobRecord{Job: j, Revision: revision + 1}
	return nil
}
func (s *store) GetJob(context.Context, string) (statestore.JobRecord, error)  { return s.job, nil }
func (s *store) GetTarget(context.Context, string, int) (config.Target, error) { return s.target, nil }
func TestRealPathOrchestrationAndPostReleaseDenial(t *testing.T) {
	a := &authority{}
	s := &store{a: a}
	r, e := Run(context.Background(), a, func(leadership.Grant) (Writer, error) { return s, nil }, []Reader{s, s, s}, "0123456789abcdef0123456789abcdef")
	if e != nil || r.Nodes != 3 || !r.Released || !r.WriteBlocked || s.job.Job.State != backupjob.Failed || s.job.Revision != 2 || s.target.Automatic || s.target.VolumeID != "" || a.active || a.releases != 1 {
		t.Fatal(r, e)
	}
}
func TestWriteFailureDoesNotRetryAndReleasesAuthority(t *testing.T) {
	a := &authority{}
	s := &store{a: a, fail: true}
	_, e := Run(context.Background(), a, func(leadership.Grant) (Writer, error) { return s, nil }, []Reader{s, s, s}, "0123456789abcdef0123456789abcdef")
	if e == nil || s.creates != 1 || a.active || a.releases != 1 {
		t.Fatal("저장 실패 재시도 또는 권한 미반납")
	}
}
func TestBindingFailureReleasesAuthority(t *testing.T) {
	a := &authority{}
	s := &store{a: a}
	_, e := Run(context.Background(), a, func(leadership.Grant) (Writer, error) { return nil, fmt.Errorf("세대 등록 실패") }, []Reader{s, s, s}, "0123456789abcdef0123456789abcdef")
	if e == nil || a.active || a.releases != 1 || s.creates != 0 {
		t.Fatal("권한 등록 실패 후 쓰기")
	}
}
