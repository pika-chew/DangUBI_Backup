package servicejournalcheck

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"volume-backup-manager/internal/backupjob"
	"volume-backup-manager/internal/config"
	"volume-backup-manager/internal/leadership"
	"volume-backup-manager/internal/servicecontrol"
	"volume-backup-manager/internal/statestore"
)

type fakeAuthority struct {
	active     bool
	generation int64
	owner      string
}

func (a *fakeAuthority) Acquire(context.Context) (leadership.Grant, error) {
	a.active = true
	return leadership.Grant{Owner: a.owner, Generation: a.generation}, nil
}
func (a *fakeAuthority) Validate(_ context.Context, g leadership.Grant) error {
	if !a.active || g.Owner != a.owner || g.Generation != a.generation {
		return leadership.ErrNotLeader
	}
	return nil
}
func (a *fakeAuthority) Release(context.Context, leadership.Grant) error {
	a.active = false
	return nil
}

type fakeStore struct {
	row       statestore.JobRecord
	grant     leadership.Grant
	authority leadership.Authority
	creates   int
}

func (s *fakeStore) SaveTarget(context.Context, config.Target) error { return nil }
func (s *fakeStore) CreateJob(ctx context.Context, j backupjob.Job) error {
	if err := s.authority.Validate(ctx, s.grant); err != nil {
		return err
	}
	s.creates++
	j.Owner = s.grant.Owner
	j.Generation = s.grant.Generation
	s.row = statestore.JobRecord{Job: j, Revision: 1}
	return nil
}
func (s *fakeStore) GetJob(context.Context, string) (statestore.JobRecord, error) { return s.row, nil }
func (s *fakeStore) SaveJob(ctx context.Context, j backupjob.Job, rev uint64) error {
	if err := s.authority.Validate(ctx, s.grant); err != nil {
		return err
	}
	if rev != s.row.Revision {
		return statestore.ErrConflict
	}
	j.Owner = s.grant.Owner
	j.Generation = s.grant.Generation
	s.row = statestore.JobRecord{Job: j, Revision: rev + 1}
	return nil
}
func (s *fakeStore) ListUnresolvedJobs(context.Context) ([]statestore.JobRecord, error) {
	if s.row.Revision == 0 || s.row.Job.State == backupjob.Failed {
		return nil, nil
	}
	return []statestore.JobRecord{s.row}, nil
}

type fakeGuest struct {
	store    *fakeStore
	unit     string
	requests int
	missing  bool
	cleaned  bool
}

func (g *fakeGuest) Run(_ context.Context, args ...string) ([]byte, error) {
	switch args[0] {
	case "findmnt":
		return []byte(`{"filesystems":[{"source":"/dev/vdb","fstype":"ext4","uuid":"fixture-fs-uuid","target":"/var/lib/jenkins"}]}`), nil
	case "docker":
		if len(args) < 2 || args[1] != "inspect" {
			return nil, fmt.Errorf("실제 서비스 제어 금지")
		}
		return []byte(`[{"ID":"container-1","State":{"Running":true,"Health":{"Status":"healthy"}},"Mounts":[{"Source":"/var/lib/jenkins","Destination":"/var/jenkins_home","RW":true}]}]`), nil
	case "systemd-run":
		if args[len(args)-1] != "/usr/bin/true" {
			return nil, fmt.Errorf("시험 명령 외 실행 금지")
		}
		g.unit = strings.TrimPrefix(args[2], "--unit=")
		if g.store.row.Job.ServiceControl == nil || g.store.row.Job.ServiceControl.Phases["probe"].Status != "requested" {
			return nil, fmt.Errorf("실행 전 DB 기록 누락")
		}
		g.requests++
		return nil, nil
	case "systemctl":
		if args[1] == "show" && args[2] == g.unit {
			if g.missing {
				return []byte("LoadState=not-found\n"), nil
			}
			return []byte("LoadState=loaded\nActiveState=active\nSubState=exited\nResult=success\nExecMainStatus=0\n"), nil
		}
		if args[1] == "stop" && args[2] == g.unit {
			g.cleaned = true
			return nil, nil
		}
	}
	return nil, fmt.Errorf("예상하지 못한 명령")
}
func TestJournalTakeoverDoesNotResubmitAndPreservesService(t *testing.T) {
	a, b := &fakeAuthority{generation: 10, owner: "A"}, &fakeAuthority{generation: 11, owner: "B"}
	s := &fakeStore{}
	g := &fakeGuest{store: s}
	bind := func(authority leadership.Authority, grant leadership.Grant) (Store, error) {
		s.authority = authority
		s.grant = grant
		return s, nil
	}
	report, err := Run(context.Background(), a, b, bind, []Reader{s, s, s}, g, "0123456789abcdef0123456789abcdef", servicecontrol.JenkinsGuestTarget("fixture-fs-uuid"))
	if err != nil {
		t.Fatal(err)
	}
	if report.Nodes != 3 || report.Requests != 1 || !report.Blocked || !g.cleaned || a.active || b.active || s.row.Job.State != backupjob.Failed || s.row.Job.ResumeRequired || s.creates != 1 {
		t.Fatalf("인계 검증 실패: %+v", report)
	}
}
func TestMissingGuestRecordBlocksResubmissionAndKeepsUnresolvedJob(t *testing.T) {
	a, b := &fakeAuthority{generation: 10, owner: "A"}, &fakeAuthority{generation: 11, owner: "B"}
	s := &fakeStore{}
	g := &fakeGuest{store: s, missing: true}
	_, err := Run(context.Background(), a, b, func(authority leadership.Authority, grant leadership.Grant) (Store, error) {
		s.authority = authority
		s.grant = grant
		return s, nil
	}, []Reader{s, s, s}, g, "0123456789abcdef0123456789abcdef", servicecontrol.JenkinsGuestTarget("fixture-fs-uuid"))
	if err == nil || g.requests != 1 || g.cleaned || !s.row.Job.ResumeRequired || s.row.Job.ServiceControl.Phases["probe"].Status != "requested" || a.active || b.active {
		t.Fatal("기록 불명 상태가 차단되지 않았습니다", err)
	}
}
