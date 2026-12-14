// Package servicejournalcheck는 서비스 중단 없는 수동 인계 검증 전용입니다.
package servicejournalcheck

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
	"volume-backup-manager/internal/statestore"
)

type Store interface {
	jobmanager.JobStore
	SaveTarget(context.Context, config.Target) error
}
type Reader interface {
	GetJob(context.Context, string) (statestore.JobRecord, error)
}
type Report struct {
	JobID    string `json:"시험_작업_ID"`
	First    int64  `json:"이전_권한_세대"`
	Second   int64  `json:"인계_권한_세대"`
	Requests int    `json:"명령_생성_요청수"`
	Blocked  bool   `json:"이전_권한_차단"`
	Nodes    int    `json:"동일_완료기록_DB수"`
	Note     string `json:"범위"`
}
type lostReply struct {
	runner   servicecontrol.GuestRunner
	requests int
	lost     bool
}

func (r *lostReply) Run(ctx context.Context, args ...string) ([]byte, error) {
	data, err := r.runner.Run(ctx, args...)
	if len(args) > 0 && args[0] == "systemd-run" {
		r.requests++
		if err == nil && !r.lost {
			r.lost = true
			return nil, fmt.Errorf("시험용 결과 수신 단절")
		}
	}
	return data, err
}

func Run(ctx context.Context, first, second leadership.Authority, bind func(leadership.Authority, leadership.Grant) (Store, error), readers []Reader, runner servicecontrol.GuestRunner, nonce string) (report Report, err error) {
	if first == nil || second == nil || bind == nil || runner == nil || len(readers) != 3 || len(nonce) != 32 || strings.Trim(nonce, "0123456789abcdef") != "" {
		return report, fmt.Errorf("시험 연결과 고유 식별자가 필요합니다")
	}
	id, name := "service-check-"+nonce, "service-validation-"+nonce
	report.JobID = id
	// 실패 시에도 확보한 권한을 반납하며 미해결 시험 이력은 지우지 않습니다.
	release := func(a leadership.Authority, g leadership.Grant) {
		cleanup, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if e := a.Release(cleanup, g); e != nil && err == nil {
			err = fmt.Errorf("시험 권한 반납 확인 필요")
		}
	}
	ga, err := first.Acquire(ctx)
	if err != nil {
		return report, err
	}
	released := false
	defer func() {
		if !released {
			release(first, ga)
		}
	}()
	report.First = ga.Generation
	sa, err := bind(first, ga)
	if err != nil {
		return report, err
	}
	pending, err := sa.ListUnresolvedJobs(ctx)
	if err != nil {
		return report, err
	}
	if len(pending) != 0 {
		return report, fmt.Errorf("기존 미해결 작업이 있어 시험을 시작하지 않습니다")
	}
	if err = sa.SaveTarget(ctx, config.Target{Name: name, Method: "cinder", Version: 1, Timezone: "UTC", FullWeekday: time.Monday, Automatic: false}); err != nil {
		return report, err
	}
	ma, err := jobmanager.New(ctx, first, ga, sa)
	if err != nil {
		return report, err
	}
	if err = ma.Create(ctx, backupjob.Job{ID: id, Target: name, SlotKey: "validation-" + nonce, ConfigVersion: 1, State: backupjob.Queued}); err != nil {
		return report, err
	}
	for _, event := range []string{"시작", "준비완료"} {
		if err = ma.Advance(ctx, id, event); err != nil {
			return report, err
		}
	}
	ja, err := ma.ServiceJournal(id)
	if err != nil {
		return report, err
	}
	target := servicecontrol.GuestTarget{Name: name, Container: "jenkins", Mount: "/var/lib/jenkins", UUID: "df100d80-7a3e-4141-a738-dd05be347cf8", Filesystem: "ext4", Device: "/dev/vdb", OperationID: id, Generation: ga.Generation}
	controller, err := servicecontrol.NewJenkinsController(target, runner, ja)
	if err != nil {
		return report, err
	}
	if err = controller.PrepareControl(ctx, name); err != nil {
		return report, err
	}
	observed := &lostReply{runner: runner}
	if e := servicecontrol.RecordedProbe(ctx, target, observed, ja); e == nil || !observed.lost {
		return report, fmt.Errorf("시험 명령의 응답 단절 조건을 만들지 못했습니다")
	}
	row, err := sa.GetJob(ctx, id)
	if err != nil {
		return report, err
	}
	if row.Job.ServiceControl == nil || row.Job.ServiceControl.Phases["probe"].Status != "requested" {
		return report, fmt.Errorf("명령 실행 전 요청 기록을 확인하지 못했습니다")
	}
	if err = first.Release(ctx, ga); err != nil {
		return report, err
	}
	released = true
	gb, err := second.Acquire(ctx)
	if err != nil {
		return report, err
	}
	defer release(second, gb)
	if gb.Generation <= ga.Generation || gb.Owner == ga.Owner {
		return report, fmt.Errorf("서로 다른 권한 소유자의 새 세대가 필요합니다")
	}
	report.Second = gb.Generation
	sb, err := bind(second, gb)
	if err != nil {
		return report, err
	}
	if e := ja.Check(ctx); !errors.Is(e, leadership.ErrNotLeader) {
		return report, fmt.Errorf("이전 권한 차단 미확인")
	}
	report.Blocked = true
	mb, err := jobmanager.New(ctx, second, gb, sb)
	if err != nil {
		return report, err
	}
	jb, err := mb.ServiceJournal(id)
	if err != nil {
		return report, err
	}
	target.Generation = gb.Generation
	if err = servicecontrol.RecordedProbe(ctx, target, observed, jb); err != nil {
		return report, err
	}
	if observed.requests != 1 {
		return report, fmt.Errorf("시험 명령이 중복 생성됐습니다")
	}
	report.Requests = observed.requests
	observation, err := servicecontrol.InspectGuest(ctx, target, runner)
	if err != nil {
		return report, err
	}
	if !observation.Running || observation.Health != "healthy" || !observation.Matches {
		return report, fmt.Errorf("시험 후 서비스 정상 상태 대조 실패")
	}
	if err = servicecontrol.CleanupRecordedProbe(ctx, target, runner, jb); err != nil {
		return report, err
	}
	row, err = sb.GetJob(ctx, id)
	if err != nil {
		return report, err
	}
	if err = mb.Reconcile(ctx, id, jobmanager.Observation{Revision: row.Revision, Outcome: "실패확정", ServiceReady: true, NoOutstandingOperation: true}); err != nil {
		return report, err
	}
	expectedRevision := row.Revision + 1
	for _, reader := range readers {
		if reader == nil {
			return report, fmt.Errorf("DB 조회 연결 누락")
		}
		readCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		e := waitCompletion(readCtx, reader, id, gb, expectedRevision)
		cancel()
		if e != nil {
			return report, e
		}
		report.Nodes++
	}
	report.Note = "os-ctl1의 서로 다른 시험 관리기 인스턴스 간 정상 권한 반납·인계입니다. true 명령만 실행하고 시험 unit은 정리했습니다. 시험 작업은 백업 성공과 구분하여 실패 종료로 보관합니다. Jenkins 중지·동결·Cinder 호출 없음. 실제 노드 장애 시험은 아닙니다."
	return report, nil
}

func waitCompletion(ctx context.Context, reader Reader, id string, g leadership.Grant, revision uint64) error {
	for {
		r, err := reader.GetJob(ctx, id)
		if err != nil && !errors.Is(err, statestore.ErrNotFound) {
			return err
		}
		if err == nil && r.Revision >= revision {
			if r.Revision != revision || r.Job.State != backupjob.Failed || r.Job.ResumeRequired || r.Job.Owner != g.Owner || r.Job.Generation != g.Generation || r.Job.ServiceControl == nil || r.Job.ServiceControl.Generation != g.Generation || r.Job.ServiceControl.Phases["probe"].Status != "complete" {
				return fmt.Errorf("DB 노드별 완료 기록 불일치")
			}
			return nil
		}
		timer := time.NewTimer(200 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			return fmt.Errorf("DB 노드 완료 기록 대조 제한시간 초과")
		case <-timer.C:
		}
	}
}
