// Package backupworker는 Active 관리기의 수동 백업 실행 경로입니다.
package backupworker

import (
	"context"
	"errors"
	"fmt"
	"time"
	"volume-backup-manager/internal/backupjob"
	"volume-backup-manager/internal/cinder"
	"volume-backup-manager/internal/config"
	"volume-backup-manager/internal/jobmanager"
	"volume-backup-manager/internal/leadership"
	"volume-backup-manager/internal/servicecontrol"
	"volume-backup-manager/internal/statestore"
)

type Store interface {
	jobmanager.JobStore
	jobmanager.BackupHistory
	GetTarget(context.Context, string, int) (config.Target, error)
}
type API interface {
	jobmanager.CinderAPI
	DeleteSnapshot(context.Context, string) error
}
type Worker struct {
	Store                                       Store
	Manager                                     *jobmanager.Manager
	Authority                                   leadership.Authority
	Grant                                       leadership.Grant
	API                                         API
	Runner                                      servicecontrol.GuestRunner
	Targets                                     map[string]config.Target
	FreezeSeconds, HealthSeconds, BackupSeconds int
	known                                       map[string]bool
	ScheduleSince                               time.Time
	RetentionEnabled                            bool
	RetentionVerification                       string
	Notifier                                    interface {
		Send(context.Context, string) error
	}
	nextPrune time.Time
}

type healthyController struct {
	*servicecontrol.JenkinsController
	seconds int
}

func (c *healthyController) Healthy(ctx context.Context, name string) error {
	bounded, cancel := context.WithTimeout(ctx, time.Duration(c.seconds)*time.Second)
	defer cancel()
	for {
		if err := c.JenkinsController.Healthy(bounded, name); err == nil {
			return nil
		}
		timer := time.NewTimer(time.Second)
		select {
		case <-bounded.Done():
			timer.Stop()
			return fmt.Errorf("서비스 정상 상태 확인 제한시간 초과")
		case <-timer.C:
		}
	}
}

func (w *Worker) tickBackup(ctx context.Context) error {
	if w.known == nil {
		w.known = map[string]bool{}
	}
	rows, err := w.Store.ListUnresolvedJobs(ctx)
	if err != nil {
		return err
	}
	for _, row := range rows {
		t, ok := w.Targets[row.Job.Target]
		if !ok || !row.Job.Manual {
			continue
		}
		// 정책 변경 중에도 진행 작업은 생성 당시 설정으로 인계·재개합니다.
		t, err = w.Store.GetTarget(ctx, row.Job.Target, row.Job.ConfigVersion)
		if err != nil {
			return err
		}
		if err = w.step(ctx, row, t); err != nil {
			return fmt.Errorf("작업 %s: %w", row.Job.ID, err)
		}
	}
	return w.cleanup(ctx)
}

func (w *Worker) controller(id string, t config.Target) (servicecontrol.Controller, error) {
	journal, err := w.Manager.ServiceJournal(id)
	if err != nil {
		return nil, err
	}
	c, err := servicecontrol.NewJenkinsController(servicecontrol.GuestTarget{Name: t.Name, Container: "jenkins", Mount: "/var/lib/jenkins", UUID: "df100d80-7a3e-4141-a738-dd05be347cf8", Filesystem: "ext4", Device: "/dev/vdb", OperationID: id, Generation: w.Grant.Generation}, w.Runner, journal)
	if err != nil {
		return nil, err
	}
	return &healthyController{c, w.HealthSeconds}, nil
}
func (w *Worker) hold(ctx context.Context, row statestore.JobRecord) error {
	row.Job.Hold = true
	if row.Job.ResumeRequired {
		row.Job.State = backupjob.RecoveryNeeded
	} else {
		row.Job.State = backupjob.NeedsCheck
	}
	return w.Store.SaveJob(ctx, row.Job, row.Revision)
}
func (w *Worker) resumeHeld(ctx context.Context, row statestore.JobRecord, t config.Target) error {
	bounded, cancel := context.WithTimeout(ctx, time.Duration(w.FreezeSeconds+w.HealthSeconds)*time.Second)
	defer cancel()
	ctx = bounded
	if err := w.hold(ctx, row); err != nil {
		return err
	}
	c, err := w.controller(row.Job.ID, t)
	if err != nil {
		return err
	}
	return w.Manager.ProcessService(ctx, row.Job.ID, c)
}

func (w *Worker) step(ctx context.Context, row statestore.JobRecord, t config.Target) error {
	j := row.Job
	if t.Name != "jenkins" || t.Preparation != "jenkins-stop-freeze" || j.ConfigVersion != t.Version || j.CinderVolumeID != t.VolumeID || j.CinderIncremental {
		return fmt.Errorf("고정된 실행 대상과 설정 버전을 대조해야 합니다")
	}
	saved, err := w.Store.GetTarget(ctx, t.Name, t.Version)
	if err != nil {
		return err
	}
	if saved.VolumeID != t.VolumeID || saved.Preparation != t.Preparation {
		return fmt.Errorf("DB 대상 설정 불일치")
	}
	if j.Hold {
		if j.ResumeRequired {
			return w.resumeHeld(ctx, row, t)
		}
		return nil
	}
	if j.State == backupjob.Queued {
		volume, err := w.API.GetVolume(ctx, t.VolumeID)
		if err != nil {
			return err
		}
		if volume.ID != t.VolumeID || (volume.Status != "in-use" && volume.Status != "available") {
			return fmt.Errorf("원본 볼륨이 백업 가능한 상태가 아닙니다")
		}
		if err = w.Manager.AdoptManual(ctx, j.ID); err != nil {
			return err
		}
		w.known[j.ID] = true
		return w.Manager.Advance(ctx, j.ID, "시작")
	}
	if !w.known[j.ID] {
		// 인계 후에는 기존 ID를 대조하며 생성 요청을 다시 보내지 않습니다.
		if j.ResumeRequired {
			if j.SnapshotID != "" && j.FreezeDeadline > time.Now().Unix() {
				snapshot, e := w.API.GetSnapshot(ctx, j.SnapshotID)
				if e != nil {
					return w.resumeHeld(ctx, row, t)
				}
				if snapshot.VolumeID != t.VolumeID {
					return w.resumeHeld(ctx, row, t)
				}
				if snapshot.Status == "creating" {
					return nil
				}
				if snapshot.Status == "available" {
					if _, e = w.Manager.InspectCinder(ctx, j.ID, w.API, false); e != nil {
						return w.resumeHeld(ctx, row, t)
					}
					w.known[j.ID] = true
					return nil
				}
			}
			return w.resumeHeld(ctx, row, t)
		}
		observation, e := servicecontrol.InspectGuest(ctx, servicecontrol.GuestTarget{Container: "jenkins", Mount: "/var/lib/jenkins", UUID: "df100d80-7a3e-4141-a738-dd05be347cf8", Filesystem: "ext4", Device: "/dev/vdb"}, w.Runner)
		if e != nil {
			return e
		}
		if _, e = w.Manager.InspectCinder(ctx, j.ID, w.API, observation.Running && observation.Health == "healthy"); e != nil {
			return e
		}
		w.known[j.ID] = true
		return nil
	}
	switch j.State {
	case backupjob.Checking:
		j.FreezeDeadline = time.Now().Unix() + int64(w.FreezeSeconds)
		if err = w.Store.SaveJob(ctx, j, row.Revision); err != nil {
			return err
		}
		c, e := w.controller(j.ID, t)
		if e != nil {
			return e
		}
		stage, cancel := context.WithDeadline(ctx, time.Unix(j.FreezeDeadline, 0))
		defer cancel()
		err = w.Manager.ProcessService(stage, j.ID, c)
	case backupjob.Snapshotting:
		if time.Now().Unix() >= j.FreezeDeadline {
			return w.resumeHeld(ctx, row, t)
		}
		err = w.Manager.ProcessCinder(ctx, j.ID, w.API, jobmanager.CinderRequest{VolumeID: t.VolumeID})
	case backupjob.Resuming, backupjob.RecoveryNeeded:
		c, e := w.controller(j.ID, t)
		if e != nil {
			return e
		}
		err = w.Manager.ProcessService(ctx, j.ID, c)
	case backupjob.BackingUp:
		if j.BackupDeadline == 0 {
			j.BackupDeadline = time.Now().Unix() + int64(w.BackupSeconds)
			return w.Store.SaveJob(ctx, j, row.Revision)
		}
		if time.Now().Unix() >= j.BackupDeadline {
			return w.hold(ctx, row)
		}
		err = w.Manager.ProcessCinder(ctx, j.ID, w.API, jobmanager.CinderRequest{VolumeID: t.VolumeID})
	case backupjob.Verifying:
		err = w.Manager.VerifyCinderMetadata(ctx, j.ID, w.API)
	case backupjob.NeedsCheck:
		if j.ResumeRequired {
			return w.resumeHeld(ctx, row, t)
		}
		return nil
	default:
		return fmt.Errorf("대조가 필요한 작업 단계입니다")
	}
	if err != nil {
		latest, e := w.Store.GetJob(ctx, j.ID)
		if e == nil && latest.Job.ResumeRequired {
			// 생성 오류나 응답 단절 때 서비스 재개를 우선하고 새 백업 생성은 차단합니다.
			if recovery := w.resumeHeld(ctx, latest, t); recovery != nil {
				return fmt.Errorf("%v; 서비스 재개 확인 필요: %w", err, recovery)
			}
		} else if e == nil && latest.Job.State != backupjob.Complete && latest.Job.State != backupjob.Failed {
			if holdErr := w.hold(ctx, latest); holdErr != nil {
				return holdErr
			}
		}
	}
	return err
}

func (w *Worker) cleanup(ctx context.Context) error {
	for name := range w.Targets {
		rows, err := w.Store.ListBackups(ctx, name)
		if err != nil {
			return err
		}
		for _, row := range rows {
			b := row.Backup
			if b.SnapshotCleanup != "pending" && b.SnapshotCleanup != "requested" && b.SnapshotCleanup != "error" {
				continue
			}
			if b.SnapshotCleanup == "error" && (b.SnapshotCleanupAttempts >= 3 || time.Now().Unix() < b.SnapshotRetryAt) {
				continue
			}
			job, err := w.Store.GetJob(ctx, b.JobID)
			if err != nil {
				return err
			}
			if job.Job.State != backupjob.Complete || job.Job.ResumeRequired || job.Job.BackupID != b.ID || job.Job.SnapshotID != b.SnapshotID || job.Job.CinderVolumeID != b.VolumeID || b.Verification != jobmanager.MetadataVerified {
				continue
			}
			snapshot, err := w.API.GetSnapshot(ctx, b.SnapshotID)
			var missing *cinder.APIError
			if errors.As(err, &missing) && missing.StatusCode == 404 {
				b.SnapshotCleanup = "done"
				if e := w.Store.SaveBackup(ctx, b, row.Revision); e != nil {
					return e
				}
				continue
			}
			if err != nil {
				return err
			}
			if snapshot.ID != b.SnapshotID || snapshot.VolumeID != b.VolumeID || snapshot.Name != b.JobID {
				return fmt.Errorf("임시 스냅샷 소유권 대조 실패")
			}
			if snapshot.Status == "deleting" {
				continue
			}
			if snapshot.Status != "available" {
				return fmt.Errorf("임시 스냅샷 정리 상태 확인 필요")
			}
			if err = w.Authority.Validate(ctx, w.Grant); err != nil {
				return err
			}
			if b.SnapshotCleanup != "requested" {
				b.SnapshotCleanup = "requested"
				b.SnapshotCleanupAttempts++
				if err = w.Store.SaveBackup(ctx, b, row.Revision); err != nil {
					return err
				}
			}
			if err = w.API.DeleteSnapshot(ctx, b.SnapshotID); err != nil {
				// 알림과 백업 성공 상태를 구분하기 위해 정리 오류를 별도로 보관합니다.
				currentRows, e := w.Store.ListBackups(ctx, name)
				if e != nil {
					return e
				}
				for _, current := range currentRows {
					if current.Backup.ID == b.ID {
						failed := current.Backup
						failed.SnapshotCleanup = "error"
						failed.SnapshotRetryAt = time.Now().Add(time.Minute).Unix()
						if e = w.Store.SaveBackup(ctx, failed, current.Revision); e != nil {
							return e
						}
						break
					}
				}
				return err
			}
		}
	}
	return nil
}
