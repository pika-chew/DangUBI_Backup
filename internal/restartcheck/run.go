// Package restartcheck는 실제 Jenkins 종료·재개를 수행하는 수동 검증 전용입니다.
package restartcheck

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"volume-backup-manager/internal/backupjob"
	"volume-backup-manager/internal/config"
	"volume-backup-manager/internal/jobmanager"
	"volume-backup-manager/internal/leadership"
	"volume-backup-manager/internal/servicecontrol"
	"volume-backup-manager/internal/servicejournalcheck"
	"volume-backup-manager/internal/statestore"
)

type Store = servicejournalcheck.Store
type Reader = servicejournalcheck.Reader
type Report struct {
	JobID    string `json:"시험_작업_ID"`
	First    int64  `json:"이전_권한_세대"`
	Second   int64  `json:"인계_권한_세대"`
	Stops    int    `json:"종료_요청수"`
	Starts   int    `json:"시작_요청수"`
	Blocked  bool   `json:"이전_권한_차단"`
	Healthy  bool   `json:"Jenkins_정상_재개"`
	Nodes    int    `json:"동일_완료기록_DB수"`
	Recovery string `json:"오류시_재개_결과,omitempty"`
	Note     string `json:"범위"`
}
type counter struct {
	runner        servicecontrol.GuestRunner
	stops, starts int
}

func (r *counter) Run(ctx context.Context, args ...string) ([]byte, error) {
	if len(args) > 0 && args[0] == "systemd-run" {
		if len(args) < 4 {
			return nil, fmt.Errorf("시험 명령 형식 오류")
		}
		if strings.HasSuffix(args[2], "-stop.service") {
			r.stops++
		} else if strings.HasSuffix(args[2], "-start.service") {
			r.starts++
		} else {
			return nil, fmt.Errorf("종료·시작 외 명령은 허용하지 않습니다")
		}
	}
	return r.runner.Run(ctx, args...)
}

func Run(ctx context.Context, first, second leadership.Authority, bind func(leadership.Authority, leadership.Grant) (Store, error), readers []Reader, runner servicecontrol.GuestRunner, nonce string) (report Report, err error) {
	if first == nil || second == nil || bind == nil || runner == nil || len(readers) != 3 || len(nonce) != 32 || strings.Trim(nonce, "0123456789abcdef") != "" {
		return report, fmt.Errorf("시험 연결과 식별자가 필요합니다")
	}
	report.JobID = "restart-check-" + nonce
	name := "restart-validation-" + nonce
	observed := &counter{runner: runner}
	target := servicecontrol.GuestTarget{Name: name, Container: "jenkins", Mount: "/var/lib/jenkins", UUID: "df100d80-7a3e-4141-a738-dd05be347cf8", Filesystem: "ext4", Device: "/dev/vdb", OperationID: report.JobID}
	var current leadership.Authority
	var grant leadership.Grant
	var manager *jobmanager.Manager
	var store Store
	var journal servicecontrol.ControlJournal
	stopArmed, finished := false, false
	// VM 타이머 대신 실행 중인 시험 관리기가 현재 권한과 기존 명령을 대조하여 재개합니다.
	defer func() {
		if stopArmed && !finished {
			recovery, cancel := context.WithTimeout(ctx, 3*time.Minute)
			e := fmt.Errorf("현재 실행 권한 없음")
			if current != nil && journal != nil {
				if e = current.Validate(recovery, grant); e == nil {
					e = resumeAndClose(recovery, target, observed, journal, manager, store)
				}
			}
			cancel()
			if e != nil {
				report.Recovery = "미확인: " + e.Error()
			} else {
				report.Recovery = "관리기에서 정상 재개·시험 종료 확인"
				report.Healthy = true
			}
		}
		report.Stops, report.Starts = observed.stops, observed.starts
		if current != nil {
			cleanup, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			e := current.Release(cleanup, grant)
			cancel()
			if e != nil && err == nil {
				err = fmt.Errorf("시험 권한 반납 확인 필요")
			}
		}
	}()
	ga, e := first.Acquire(ctx)
	if e != nil {
		return report, e
	}
	current, grant = first, ga
	report.First = ga.Generation
	target.Generation = ga.Generation
	store, err = bind(first, ga)
	if err != nil {
		return report, err
	}
	pending, e := store.ListUnresolvedJobs(ctx)
	if e != nil {
		return report, e
	}
	if len(pending) != 0 {
		return report, fmt.Errorf("기존 미해결 작업이 있어 종료 시험을 시작하지 않습니다")
	}
	if err = store.SaveTarget(ctx, config.Target{Name: name, Method: "cinder", Version: 1, Timezone: "UTC", FullWeekday: time.Monday, Automatic: false}); err != nil {
		return report, err
	}
	manager, err = jobmanager.New(ctx, first, ga, store)
	if err != nil {
		return report, err
	}
	if err = manager.Create(ctx, backupjob.Job{ID: report.JobID, Target: name, SlotKey: "validation-" + nonce, ConfigVersion: 1, State: backupjob.Queued}); err != nil {
		return report, err
	}
	for _, event := range []string{"시작", "준비완료"} {
		if err = manager.Advance(ctx, report.JobID, event); err != nil {
			return report, err
		}
	}
	journal, err = manager.ServiceJournal(report.JobID)
	if err != nil {
		return report, err
	}
	controller, e := servicecontrol.NewJenkinsController(target, observed, journal)
	if e != nil {
		return report, e
	}
	if err = controller.PrepareControl(ctx, name); err != nil {
		return report, err
	}
	row, e := store.GetJob(ctx, report.JobID)
	if e != nil {
		return report, e
	}
	row.Job.ServiceStopRequested = true
	if err = store.SaveJob(ctx, row.Job, row.Revision); err != nil {
		return report, err
	}
	stopArmed = true
	stopCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	err = controller.Stop(stopCtx, name)
	cancel()
	if err != nil {
		return report, err
	}
	// 정상 종료 완료가 기록된 후에만 A가 권한을 반납합니다.
	oldJournal := journal
	if err = first.Release(ctx, ga); err != nil {
		return report, err
	}
	current = nil
	journal = nil
	gb, e := second.Acquire(ctx)
	if e != nil {
		return report, e
	}
	current, grant = second, gb
	report.Second = gb.Generation
	target.Generation = gb.Generation
	if gb.Generation <= ga.Generation || gb.Owner == ga.Owner {
		return report, fmt.Errorf("새 소유자의 권한 세대가 필요합니다")
	}
	store, err = bind(second, gb)
	if err != nil {
		return report, err
	}
	if e = oldJournal.Check(ctx); !errors.Is(e, leadership.ErrNotLeader) {
		return report, fmt.Errorf("이전 권한 차단 미확인")
	}
	report.Blocked = true
	manager, err = jobmanager.New(ctx, second, gb, store)
	if err != nil {
		return report, err
	}
	journal, err = manager.ServiceJournal(report.JobID)
	if err != nil {
		return report, err
	}
	resumeCtx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	err = resumeAndClose(resumeCtx, target, observed, journal, manager, store)
	cancel()
	if err != nil {
		return report, err
	}
	finished = true
	report.Healthy = true
	if observed.stops != 1 || observed.starts != 1 {
		return report, fmt.Errorf("종료 또는 시작 요청수가 1회가 아닙니다")
	}
	row, err = store.GetJob(ctx, report.JobID)
	if err != nil {
		return report, err
	}
	for _, reader := range readers {
		readCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		e = waitRecord(readCtx, reader, report.JobID, gb, row.Revision)
		cancel()
		if e != nil {
			return report, e
		}
		report.Nodes++
	}
	report.Note = "실제 Jenkins 정상 종료 후 os-ctl1의 다른 시험 인스턴스가 권한을 인계받아 동일 컨테이너를 재개했습니다. 동결·Cinder 호출 없음. 실제 노드 장애 시험은 아닙니다. 시험 작업은 백업 성공과 구분하여 실패 종료로 보관합니다."
	return report, nil
}

func resumeAndClose(ctx context.Context, t servicecontrol.GuestTarget, r servicecontrol.GuestRunner, j servicecontrol.ControlJournal, m *jobmanager.Manager, s Store) error {
	c, err := servicecontrol.NewJenkinsController(t, r, j)
	if err != nil {
		return err
	}
	if err = c.Resume(ctx, t.Name); err != nil {
		return err
	}
	for {
		if err = c.Healthy(ctx, t.Name); err == nil {
			break
		}
		if e := j.Check(ctx); e != nil {
			return e
		}
		timer := time.NewTimer(time.Second)
		select {
		case <-ctx.Done():
			timer.Stop()
			return fmt.Errorf("Jenkins 정상 재개 확인 제한시간 초과")
		case <-timer.C:
		}
	}
	if err = c.CompleteControl(ctx, t.Name); err != nil {
		return err
	}
	if err = servicecontrol.CleanupRestartTrial(ctx, t, r, j); err != nil {
		return err
	}
	row, err := s.GetJob(ctx, t.OperationID)
	if err != nil {
		return err
	}
	return m.Reconcile(ctx, t.OperationID, jobmanager.Observation{Revision: row.Revision, Outcome: "실패확정", ServiceReady: true, NoOutstandingOperation: true})
}

func waitRecord(ctx context.Context, r Reader, id string, g leadership.Grant, revision uint64) error {
	if r == nil {
		return fmt.Errorf("DB 조회 연결 누락")
	}
	for {
		row, err := r.GetJob(ctx, id)
		if err != nil && !errors.Is(err, statestore.ErrNotFound) {
			return err
		}
		if err == nil && row.Revision >= revision {
			c := row.Job.ServiceControl
			if row.Revision != revision || row.Job.State != backupjob.Failed || row.Job.ResumeRequired || row.Job.Owner != g.Owner || row.Job.Generation != g.Generation || c == nil || c.Generation != g.Generation || c.Phases["stop"].Status != "complete" || c.Phases["start"].Status != "complete" || len(c.Phases) != 2 {
				return fmt.Errorf("DB 노드의 종료·재개 이력이 다릅니다")
			}
			return nil
		}
		timer := time.NewTimer(200 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			return fmt.Errorf("DB 이력 대조 제한시간 초과")
		case <-timer.C:
		}
	}
}
