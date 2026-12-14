package retention

import (
	"context"
	"fmt"
	"reflect"
	"testing"
	"time"
	"volume-backup-manager/internal/backupjob"
	"volume-backup-manager/internal/config"
	"volume-backup-manager/internal/statestore"
)

type historyFixture struct {
	target  config.Target
	rows    []statestore.StoredBackup
	jobs    map[string]statestore.JobRecord
	pending bool
	fail    bool
}

func (h *historyFixture) GetTarget(context.Context, string, int) (config.Target, error) {
	return h.target, nil
}
func (h *historyFixture) GetJob(_ context.Context, id string) (statestore.JobRecord, error) {
	j, ok := h.jobs[id]
	if !ok {
		return j, fmt.Errorf("작업 없음")
	}
	return j, nil
}
func (h *historyFixture) ListJobs(context.Context, string) ([]statestore.JobRecord, error) {
	if h.pending {
		return []statestore.JobRecord{{Job: backupjob.Job{Target: h.target.Name, State: backupjob.NeedsCheck}}}, nil
	}
	return nil, nil
}
func (h *historyFixture) ListBackups(context.Context, string) ([]statestore.StoredBackup, error) {
	if h.fail {
		return nil, fmt.Errorf("조회 실패")
	}
	return h.rows, nil
}
func historyData() *historyFixture {
	t := config.Defaults()[0]
	t.VolumeID = "v1"
	return &historyFixture{target: t, jobs: map[string]statestore.JobRecord{}}
}
func (h *historyFixture) add(id, parent string, when time.Time) {
	inc := parent != ""
	jobID := "job-" + id
	h.rows = append(h.rows, statestore.StoredBackup{Backup: statestore.BackupRecord{ID: id, JobID: jobID, Target: h.target.Name, VolumeID: "v1", SnapshotID: "snap-" + id, DataTime: when, State: "available", Incremental: &inc, ParentID: &parent, RestoreVerified: true, Verification: statestore.RestoreVerificationPassed}, Revision: 1})
	h.jobs[jobID] = statestore.JobRecord{Job: backupjob.Job{ID: jobID, Target: h.target.Name, ConfigVersion: 1, CinderVolumeID: "v1", SnapshotID: "snap-" + id, BackupID: id, State: backupjob.Complete}, Revision: 1}
}
func TestHistoryFullCountKeepsChains(t *testing.T) {
	h := historyData()
	now := time.Date(2026, 11, 15, 0, 0, 0, 0, time.UTC)
	for i := 0; i < 5; i++ {
		id := fmt.Sprintf("f%d", i)
		h.add(id, "", now.AddDate(0, 0, -35+i*7))
		h.add("i"+id, id, now.AddDate(0, 0, -34+i*7))
	}
	r, e := FromHistory(context.Background(), h, "mysql", 1, now)
	if e != nil {
		t.Fatal(e)
	}
	if len(r.Blocked) != 0 || !reflect.DeepEqual(r.Candidates, []string{"if0", "f0"}) || len(r.Protected) != 8 || r.DeleteEnabled {
		t.Fatalf("보존 계획 오류: %+v", r)
	}
}
func TestHistoryDaysProtectsLastGood(t *testing.T) {
	h := historyData()
	h.target.Retention = config.Retention{Days: 14}
	now := time.Date(2026, 11, 15, 0, 0, 0, 0, time.UTC)
	h.add("old", "", now.AddDate(0, 0, -40))
	h.add("last", "", now.AddDate(0, 0, -30))
	r, e := FromHistory(context.Background(), h, "mysql", 1, now)
	if e != nil || !reflect.DeepEqual(r.Candidates, []string{"old"}) || !reflect.DeepEqual(r.Protected, []string{"last"}) {
		t.Fatal(r, e)
	}
}
func TestHistoryMissingParentBlocksAll(t *testing.T) {
	h := historyData()
	now := time.Now().UTC()
	h.add("f1", "", now.Add(-time.Hour))
	h.rows[0].Backup.ParentID = nil
	r, e := FromHistory(context.Background(), h, "mysql", 1, now)
	if e != nil || len(r.Candidates) != 0 || len(r.Blocked) == 0 || len(r.Protected) != 1 {
		t.Fatal(r, e)
	}
}
func TestHistoryMetadataDoesNotMeanRestoreVerified(t *testing.T) {
	h := historyData()
	now := time.Now().UTC()
	h.add("f1", "", now.Add(-time.Hour))
	h.rows[0].Backup.RestoreVerified = false
	h.rows[0].Backup.Verification = "메타데이터검증완료·복구미검증"
	r, e := FromHistory(context.Background(), h, "mysql", 1, now)
	if e != nil || len(r.Candidates) != 0 || len(r.Blocked) == 0 {
		t.Fatal(r, e)
	}
}
func TestHistoryPendingBlocksPlanning(t *testing.T) {
	h := historyData()
	h.pending = true
	now := time.Now().UTC()
	h.add("f1", "", now.Add(-time.Hour))
	r, e := FromHistory(context.Background(), h, "mysql", 1, now)
	if e != nil || len(r.Blocked) == 0 || len(r.Candidates) != 0 {
		t.Fatal(r, e)
	}
}
func TestHistoryScopeChangesAreProtected(t *testing.T) {
	h := historyData()
	now := time.Now().UTC()
	h.add("f1", "", now.Add(-time.Hour))
	h.add("other", "", now.Add(-2*time.Hour))
	r := h.jobs["job-other"]
	r.Job.ConfigVersion = 2
	h.jobs["job-other"] = r
	plan, e := FromHistory(context.Background(), h, "mysql", 1, now)
	if e != nil || len(plan.Protected) != 2 || len(plan.Candidates) != 0 {
		t.Fatal(plan, e)
	}
}
func TestHistoryBrokenChainBlocksAll(t *testing.T) {
	h := historyData()
	now := time.Now().UTC()
	h.add("i1", "missing", now.Add(-time.Hour))
	r, e := FromHistory(context.Background(), h, "mysql", 1, now)
	if e != nil || len(r.Blocked) == 0 || len(r.Candidates) != 0 {
		t.Fatal(r, e)
	}
}
func TestHistoryReadErrorReturnsNoCandidates(t *testing.T) {
	h := historyData()
	h.fail = true
	r, e := FromHistory(context.Background(), h, "mysql", 1, time.Now().UTC())
	if e == nil || len(r.Candidates) != 0 {
		t.Fatal(r, e)
	}
}
