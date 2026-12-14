package backupworker

import (
	"context"
	"fmt"
	"testing"
	"time"
	"volume-backup-manager/internal/backupjob"
	"volume-backup-manager/internal/cinder"
	"volume-backup-manager/internal/jobmanager"
	"volume-backup-manager/internal/statestore"
)

type policyStore struct {
	*store
	past    []statestore.JobRecord
	creates int
}

func (s *policyStore) ListJobs(context.Context, string) ([]statestore.JobRecord, error) {
	return append(append([]statestore.JobRecord{}, s.past...), s.row), nil
}
func (s *policyStore) GetJob(_ context.Context, id string) (statestore.JobRecord, error) {
	if s.row.Job.ID == id {
		return s.row, nil
	}
	for _, row := range s.past {
		if row.Job.ID == id {
			return row, nil
		}
	}
	return statestore.JobRecord{}, statestore.ErrNotFound
}
func (s *policyStore) CreateJob(_ context.Context, j backupjob.Job) error {
	s.creates++
	s.past = append(s.past, s.row)
	j.Owner = "A"
	j.Generation = 2
	s.row = statestore.JobRecord{Job: j, Revision: 1}
	return nil
}
func (s *policyStore) SetNotification(_ context.Context, id, kind, state string, revision uint64) error {
	if s.row.Job.ID != id || s.row.Revision != revision {
		return statestore.ErrConflict
	}
	if s.row.Job.Notifications == nil {
		s.row.Job.Notifications = map[string]string{}
	}
	s.row.Job.Notifications[kind] = state
	s.row.Revision++
	return nil
}

type policyAPI struct {
	*api
	live    map[string]cinder.Backup
	deleted []string
}

func (a *policyAPI) GetBackup(_ context.Context, id string) (cinder.Backup, error) {
	if b, ok := a.live[id]; ok {
		return b, nil
	}
	return cinder.Backup{}, &cinder.APIError{StatusCode: 404}
}
func (a *policyAPI) DeleteBackup(_ context.Context, id string) error {
	a.deleted = append(a.deleted, id)
	delete(a.live, id)
	return nil
}

type sender struct {
	calls int
	fail  bool
}

func (s *sender) Send(context.Context, string) error {
	s.calls++
	if s.fail {
		return fmt.Errorf("알림 응답 단절")
	}
	return nil
}

func TestScheduledSlotSurvivesRestartAndManualWorkDoesNotMoveIt(t *testing.T) {
	w, base, _, _ := setup(t)
	base.row.Job.State = backupjob.Complete
	s := &policyStore{store: base}
	w.Store = s
	manager, err := jobmanager.New(context.Background(), w.Authority, w.Grant, s)
	if err != nil {
		t.Fatal(err)
	}
	w.Manager = manager
	at := time.Now().UTC().Add(-time.Hour).Truncate(time.Minute)
	target := base.target
	target.Automatic = true
	target.Timezone = "UTC"
	target.FullWeekday = at.Weekday()
	target.FullTime = at.Format("15:04")
	w.Targets[target.Name] = target
	w.ScheduleSince = at.Add(-time.Minute)
	if err = w.schedule(context.Background()); err != nil {
		t.Fatal(err)
	}
	if s.creates != 1 || s.row.Job.ScheduledAtUnix != at.Unix() {
		t.Fatal("누락 예약 한 건이 등록되지 않았습니다")
	}
	if err = w.schedule(context.Background()); err != nil {
		t.Fatal(err)
	}
	s.row.Job.State = backupjob.Complete
	w.known = nil
	if err = w.schedule(context.Background()); err != nil {
		t.Fatal(err)
	}
	if s.creates != 1 {
		t.Fatal("완료·재시작 후 같은 슬롯을 다시 등록했습니다")
	}
}

func TestRetentionKeepsLatestAndRejectsLiveDependentBackups(t *testing.T) {
	for _, dependent := range []bool{false, true} {
		t.Run(fmt.Sprint(dependent), func(t *testing.T) {
			w, base, g, original := setup(t)
			old, newID := "old-backup", "new-backup"
			oldJob := base.row
			oldJob.Job.ID = "old-job"
			oldJob.Job.BackupID = old
			oldJob.Job.State = backupjob.Complete
			base.row.Job.ID = "new-job"
			base.row.Job.BackupID = newID
			base.row.Job.State = backupjob.Complete
			s := &policyStore{store: base, past: []statestore.JobRecord{oldJob}}
			w.Store = s
			full, no := false, false
			for _, item := range []struct {
				id, job string
				days    int
			}{{old, "old-job", 21}, {newID, "new-job", 1}} {
				base.backups = append(base.backups, statestore.StoredBackup{Backup: statestore.BackupRecord{ID: item.id, JobID: item.job, Target: "jenkins", VolumeID: "volume1", Incremental: &full, DataTime: time.Now().AddDate(0, 0, -item.days), State: "available", Verification: jobmanager.MetadataVerified}, Revision: 1})
			}
			api := &policyAPI{api: original, live: map[string]cinder.Backup{old: {ID: old, VolumeID: "volume1", Status: "available", IsIncremental: &full, HasDependentBackups: &dependent}, newID: {ID: newID, VolumeID: "volume1", Status: "available", IsIncremental: &full, HasDependentBackups: &no}}}
			w.API = api
			target := base.target
			target.Retention.Days = 14
			w.Targets[target.Name] = target
			w.RetentionEnabled = true
			w.RetentionVerification = "metadata"
			err := w.prune(context.Background())
			if dependent {
				if err == nil || len(api.deleted) != 0 {
					t.Fatal("실제 증분 의존 백업을 삭제했습니다")
				}
			} else {
				if err != nil || len(api.deleted) != 1 || api.deleted[0] != old {
					t.Fatal("만료 백업 정리 또는 최신 보호 실패", err)
				}
			}
			if !g.running {
				t.Fatal("보존 정리가 서비스를 중지했습니다")
			}
		})
	}
}

func TestUncertainSlackDeliveryIsNotResentAndDoesNotChangeBackupState(t *testing.T) {
	w, base, _, _ := setup(t)
	base.row.Job.State = backupjob.Checking
	base.row.Job.CreatedAtUnix = time.Now().Unix()
	s := &policyStore{store: base}
	w.Store = s
	sender := &sender{fail: true}
	w.Notifier = sender
	if w.notify(context.Background()) == nil {
		t.Fatal("알림 응답 단절이 누락됐습니다")
	}
	if err := w.notify(context.Background()); err != nil {
		t.Fatal(err)
	}
	if sender.calls != 1 || base.row.Job.State != backupjob.Checking || base.row.Job.Notifications["start"] != "unknown" {
		t.Fatal("알림 중복 전송 또는 백업 상태 변경")
	}
}
