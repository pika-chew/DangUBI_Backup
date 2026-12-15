package restartcheck

import (
	"context"
	"encoding/json"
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
	store         *fakeStore
	units         map[string]string
	running       bool
	stops, starts int
	lost          string
	outage        bool
}

func (g *fakeGuest) Run(_ context.Context, args ...string) ([]byte, error) {
	if g.outage && g.stops > 0 {
		return nil, fmt.Errorf("게스트 통신 단절")
	}
	switch args[0] {
	case "findmnt":
		return []byte(`{"filesystems":[{"source":"/dev/vdb","fstype":"ext4","uuid":"fixture-fs-uuid","target":"/var/lib/jenkins"}]}`), nil
	case "docker":
		if args[1] != "inspect" {
			return nil, fmt.Errorf("systemd 밖 직접 제어 금지")
		}
		return json.Marshal([]any{map[string]any{"ID": "container-1", "State": map[string]any{"Running": g.running, "Health": map[string]any{"Status": "healthy"}}, "Mounts": []any{map[string]any{"Source": "/var/lib/jenkins", "Destination": "/var/jenkins_home", "RW": true}}}})
	case "systemd-run":
		unit := strings.TrimPrefix(args[2], "--unit=")
		phase := ""
		if strings.HasSuffix(unit, "-stop.service") {
			phase = "stop"
			g.stops++
			g.running = false
		} else if strings.HasSuffix(unit, "-start.service") {
			phase = "start"
			g.starts++
			g.running = true
		} else {
			return nil, fmt.Errorf("종료·시작 외 명령 금지")
		}
		if !g.store.row.Job.ServiceStopRequested || g.store.row.Job.ServiceControl.Phases[phase].Status != "requested" {
			return nil, fmt.Errorf("실행 전 DB 요청 누락")
		}
		g.units[unit] = "done"
		if phase == g.lost {
			return nil, fmt.Errorf("시험 응답 단절")
		}
		return nil, nil
	case "systemctl":
		if args[1] == "show" {
			if g.units[args[2]] == "" {
				return []byte("LoadState=not-found\n"), nil
			}
			if len(args) == 4 {
				return []byte("LoadState=loaded\n"), nil
			}
			return []byte("LoadState=loaded\nActiveState=active\nSubState=exited\nResult=success\nExecMainStatus=0\n"), nil
		}
		if args[1] == "stop" {
			delete(g.units, args[2])
			return nil, nil
		}
	}
	return nil, fmt.Errorf("예상하지 못한 명령")
}

func TestGuestUnreachableAfterStopKeepsRecoveryRequired(t *testing.T) {
	a, b := &fakeAuthority{generation: 10, owner: "A"}, &fakeAuthority{generation: 11, owner: "B"}
	s := &fakeStore{}
	g := &fakeGuest{store: s, running: true, units: map[string]string{}, outage: true}
	report, err := Run(context.Background(), a, b, func(authority leadership.Authority, grant leadership.Grant) (Store, error) {
		s.authority = authority
		s.grant = grant
		return s, nil
	}, []Reader{s, s, s}, g, "0123456789abcdef0123456789abcdef", servicecontrol.JenkinsGuestTarget("fixture-fs-uuid"))
	if err == nil || report.Healthy || !strings.HasPrefix(report.Recovery, "미확인:") || !s.row.Job.ResumeRequired || s.row.Job.State == backupjob.Failed || g.starts != 0 || a.active || b.active {
		t.Fatalf("재개 미확인이 완료로 처리됐습니다: %+v, %v", report, err)
	}
}
func TestActualStopAndResumeTakeover(t *testing.T) {
	a, b := &fakeAuthority{generation: 10, owner: "A"}, &fakeAuthority{generation: 11, owner: "B"}
	s := &fakeStore{}
	g := &fakeGuest{store: s, running: true, units: map[string]string{}}
	bind := func(authority leadership.Authority, grant leadership.Grant) (Store, error) {
		s.authority = authority
		s.grant = grant
		return s, nil
	}
	report, err := Run(context.Background(), a, b, bind, []Reader{s, s, s}, g, "0123456789abcdef0123456789abcdef", servicecontrol.JenkinsGuestTarget("fixture-fs-uuid"))
	if err != nil {
		t.Fatal(err)
	}
	if !report.Healthy || !report.Blocked || report.Nodes != 3 || report.Stops != 1 || report.Starts != 1 || !g.running || len(g.units) != 0 || s.row.Job.ResumeRequired || a.active || b.active {
		t.Fatalf("정상 재개 대조 실패: %+v", report)
	}
}
func TestLostReplyIsRecoveredByCurrentManagerWithoutDuplicateCommands(t *testing.T) {
	for _, phase := range []string{"stop", "start"} {
		t.Run(phase, func(t *testing.T) {
			a, b := &fakeAuthority{generation: 10, owner: "A"}, &fakeAuthority{generation: 11, owner: "B"}
			s := &fakeStore{}
			g := &fakeGuest{store: s, running: true, units: map[string]string{}, lost: phase}
			report, err := Run(context.Background(), a, b, func(authority leadership.Authority, grant leadership.Grant) (Store, error) {
				s.authority = authority
				s.grant = grant
				return s, nil
			}, []Reader{s, s, s}, g, "0123456789abcdef0123456789abcdef", servicecontrol.JenkinsGuestTarget("fixture-fs-uuid"))
			if err == nil || !report.Healthy || report.Recovery == "" || g.stops != 1 || g.starts != 1 || !g.running || s.row.Job.ResumeRequired || s.row.Job.State != backupjob.Failed || len(g.units) != 0 || a.active || b.active {
				t.Fatalf("응답 단절 후 관리기 재개 실패: %+v, %v", report, err)
			}
		})
	}
}
