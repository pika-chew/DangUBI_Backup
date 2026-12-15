package backupworker

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"
	"volume-backup-manager/internal/backupjob"
	"volume-backup-manager/internal/cinder"
	"volume-backup-manager/internal/config"
	"volume-backup-manager/internal/jobmanager"
	"volume-backup-manager/internal/leadership"
	"volume-backup-manager/internal/servicecontrol"
	"volume-backup-manager/internal/statestore"
)

type authority struct{}

func (*authority) Acquire(context.Context) (leadership.Grant, error) {
	return leadership.Grant{Owner: "A", Generation: 2}, nil
}
func (*authority) Validate(context.Context, leadership.Grant) error { return nil }
func (*authority) Release(context.Context, leadership.Grant) error  { return nil }

type store struct {
	row     statestore.JobRecord
	target  config.Target
	backups []statestore.StoredBackup
}

func (s *store) GetJob(context.Context, string) (statestore.JobRecord, error) { return s.row, nil }
func (s *store) CreateJob(context.Context, backupjob.Job) error {
	return fmt.Errorf("입력 요청을 재생성하면 안 됩니다")
}
func (s *store) SaveJob(_ context.Context, j backupjob.Job, rev uint64) error {
	if s.row.Revision != rev {
		return statestore.ErrConflict
	}
	j.Owner = "A"
	j.Generation = 2
	s.row = statestore.JobRecord{Job: j, Revision: rev + 1}
	return nil
}
func (s *store) ListUnresolvedJobs(context.Context) ([]statestore.JobRecord, error) {
	if s.row.Job.State == backupjob.Complete || s.row.Job.State == backupjob.Failed {
		return nil, nil
	}
	return []statestore.JobRecord{s.row}, nil
}
func (s *store) GetTarget(context.Context, string, int) (config.Target, error) { return s.target, nil }
func (s *store) ListBackups(context.Context, string) ([]statestore.StoredBackup, error) {
	return s.backups, nil
}
func (s *store) SaveBackup(_ context.Context, b statestore.BackupRecord, rev uint64) error {
	if rev == 0 {
		s.backups = append(s.backups, statestore.StoredBackup{Backup: b, Revision: 1})
		return nil
	}
	if s.backups[0].Revision != rev {
		return statestore.ErrConflict
	}
	s.backups[0] = statestore.StoredBackup{Backup: b, Revision: rev + 1}
	return nil
}

type guest struct {
	running, frozen bool
	units           map[string]bool
	stops, starts   int
}

func (g *guest) Run(_ context.Context, args ...string) ([]byte, error) {
	switch args[0] {
	case "findmnt":
		return []byte(`{"filesystems":[{"source":"/dev/vdb","fstype":"ext4","uuid":"fixture-fs-uuid","target":"/var/lib/jenkins"}]}`), nil
	case "docker":
		return json.Marshal([]any{map[string]any{"ID": "container-1", "State": map[string]any{"Running": g.running, "Health": map[string]any{"Status": "healthy"}}, "Mounts": []any{map[string]any{"Source": "/var/lib/jenkins", "Destination": "/var/jenkins_home", "RW": true}}}})
	case "systemd-run":
		unit := strings.TrimPrefix(args[2], "--unit=")
		g.units[unit] = true
		switch {
		case strings.HasSuffix(unit, "-stop.service"):
			g.running = false
			g.stops++
		case strings.HasSuffix(unit, "-freeze.service"):
			g.frozen = true
		case strings.HasSuffix(unit, "-thaw.service"):
			g.frozen = false
		case strings.HasSuffix(unit, "-start.service"):
			g.running = true
			g.starts++
		}
		return nil, nil
	case "systemctl":
		return []byte("LoadState=loaded\nActiveState=active\nSubState=exited\nResult=success\nExecMainStatus=0\n"), nil
	}
	return nil, fmt.Errorf("예상 밖 명령")
}

type api struct {
	guest                       *guest
	store                       *store
	snapshots, backups, deletes int
	deleted, lostSnapshot       bool
}

func (a *api) GetVolume(context.Context, string) (cinder.Volume, error) {
	return cinder.Volume{ID: "volume1", Status: "in-use"}, nil
}
func (a *api) CreateSnapshot(context.Context, string, string) (string, error) {
	if !a.guest.frozen || a.guest.running {
		return "", fmt.Errorf("일관성 확보 전 스냅샷 요청")
	}
	a.snapshots++
	if a.lostSnapshot {
		return "", fmt.Errorf("응답 단절")
	}
	return "snapshot1", nil
}
func (a *api) GetSnapshot(context.Context, string) (cinder.Snapshot, error) {
	if a.deleted {
		return cinder.Snapshot{}, &cinder.APIError{StatusCode: 404}
	}
	return cinder.Snapshot{ID: "snapshot1", VolumeID: "volume1", Name: a.store.row.Job.ID, Status: "available", CreatedAt: "2026-11-16T01:00:00Z"}, nil
}
func (a *api) CreateBackup(context.Context, string, string, bool, string) (string, error) {
	if !a.guest.running || a.guest.frozen {
		return "", fmt.Errorf("서비스 재개 전 백업 요청")
	}
	a.backups++
	return "backup1", nil
}
func (a *api) GetBackup(context.Context, string) (cinder.Backup, error) {
	snapshot := "snapshot1"
	incremental := false
	return cinder.Backup{ID: "backup1", VolumeID: "volume1", SnapshotID: &snapshot, IsIncremental: &incremental, Status: "available", DataTimestamp: "2026-11-16T01:00:00Z"}, nil
}
func (a *api) ListBackups(context.Context, string) ([]cinder.Backup, error) { return nil, nil }
func (a *api) SnapshotStatus(context.Context, string) (string, error)       { return "available", nil }
func (a *api) BackupStatus(context.Context, string) (string, error)         { return "available", nil }
func (a *api) DeleteSnapshot(context.Context, string) error {
	if a.store.row.Job.State != backupjob.Complete {
		return fmt.Errorf("완료 확인 전 삭제")
	}
	a.deletes++
	a.deleted = true
	return nil
}
func setup(t *testing.T) (*Worker, *store, *guest, *api) {
	t.Helper()
	target := config.Target{Name: "jenkins", VolumeID: "volume1", Version: 2, Method: "cinder", Timezone: "Asia/Seoul", FullWeekday: time.Saturday, Preparation: "jenkins-stop-freeze"}
	s := &store{target: target, row: statestore.JobRecord{Job: backupjob.Job{ID: "manual-test", SlotKey: "manual-manual-test", Target: "jenkins", ConfigVersion: 2, State: backupjob.Queued, Manual: true, CinderVolumeID: "volume1"}, Revision: 1}}
	a := &authority{}
	grant, _ := a.Acquire(context.Background())
	manager, err := jobmanager.New(context.Background(), a, grant, s)
	if err != nil {
		t.Fatal(err)
	}
	g := &guest{running: true, units: map[string]bool{}}
	c := &api{guest: g, store: s}
	return &Worker{Store: s, Manager: manager, Authority: a, Grant: grant, API: c, Runner: g, Guest: servicecontrol.JenkinsGuestTarget("fixture-fs-uuid"), Targets: map[string]config.Target{"jenkins": target}, FreezeSeconds: 180, HealthSeconds: 30, BackupSeconds: 7200}, s, g, c
}
func TestManualBackupRestoresServiceBeforeCopyAndCleansOnlyAfterSuccess(t *testing.T) {
	w, s, g, a := setup(t)
	updated := w.Targets["jenkins"]
	updated.Version++
	w.Targets["jenkins"] = updated
	for i := 0; i < 14; i++ {
		if err := w.Tick(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	if s.row.Job.State != backupjob.Complete || !g.running || g.frozen || g.stops != 1 || g.starts != 1 || a.snapshots != 1 || a.backups != 1 || a.deletes != 1 || len(s.backups) != 1 || s.backups[0].Backup.SnapshotCleanup != "done" {
		t.Fatalf("전체 흐름 결과 불일치: %+v", s.row.Job)
	}
}
func TestUnknownSnapshotAcceptanceResumesServiceAndBlocksNewRequests(t *testing.T) {
	w, s, g, a := setup(t)
	a.lostSnapshot = true
	for i := 0; i < 8; i++ {
		_ = w.Tick(context.Background())
	}
	if !g.running || g.frozen || !s.row.Job.Hold || s.row.Job.ResumeRequired || s.row.Job.State != backupjob.NeedsCheck || a.snapshots != 1 || a.backups != 0 || a.deletes != 0 {
		t.Fatalf("접수 불명 차단·재개 실패: %+v", s.row.Job)
	}
}
