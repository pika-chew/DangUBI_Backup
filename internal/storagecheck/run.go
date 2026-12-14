// Package storagecheck는 수동 운영 검증 전용입니다. 백업 실행기를 호출하지 않습니다.
package storagecheck

import (
	"context"
	"errors"
	"fmt"
	"time"
	"volume-backup-manager/internal/backupjob"
	"volume-backup-manager/internal/config"
	"volume-backup-manager/internal/leadership"
	"volume-backup-manager/internal/statestore"
)

type Reader interface {
	GetJob(context.Context, string) (statestore.JobRecord, error)
	GetTarget(context.Context, string, int) (config.Target, error)
}
type Writer interface {
	Reader
	SaveTarget(context.Context, config.Target) error
	CreateJob(context.Context, backupjob.Job) error
	SaveJob(context.Context, backupjob.Job, uint64) error
}
type Report struct {
	Target       string `json:"시험_대상"`
	JobID        string `json:"시험_작업_ID"`
	Generation   int64  `json:"권한_세대"`
	Nodes        int    `json:"동일_기록_조회_DB수"`
	Released     bool   `json:"권한_반납"`
	WriteBlocked bool   `json:"반납_후_쓰기_차단"`
	Note         string `json:"범위"`
}

func Run(ctx context.Context, a leadership.Authority, bind func(leadership.Grant) (Writer, error), readers []Reader, nonce string) (result Report, err error) {
	if a == nil || bind == nil || len(readers) != 3 || len(nonce) != 32 {
		return result, fmt.Errorf("검증 연결과 고유 식별자를 확인하십시오")
	}
	for _, r := range readers {
		if r == nil {
			return result, fmt.Errorf("조회 연결이 필요합니다")
		}
	}
	grant, err := a.Acquire(ctx)
	if err != nil {
		return result, err
	}
	released := false
	defer func() {
		if !released {
			cleanup, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			if e := a.Release(cleanup, grant); e != nil && err == nil {
				err = fmt.Errorf("시험 권한 반납 확인이 필요합니다")
			}
		}
	}()
	writer, err := bind(grant)
	if err != nil {
		return result, err
	}
	name := "storage-validation-" + nonce
	target := config.Target{Name: name, Method: "cinder", Version: 1, Timezone: "UTC", FullWeekday: time.Monday, Automatic: false}
	if err := writer.SaveTarget(ctx, target); err != nil {
		return result, err
	}
	job := backupjob.Job{ID: "storage-check-" + nonce, Target: name, SlotKey: "validation-" + nonce, ConfigVersion: 1, State: backupjob.Queued}
	if err := writer.CreateJob(ctx, job); err != nil {
		return result, err
	}
	row, err := writer.GetJob(ctx, job.ID)
	if err != nil {
		return result, err
	}
	next, err := backupjob.AuthorizedStep(ctx, a, grant, row.Job, "실패")
	if err != nil {
		return result, err
	}
	if err := writer.SaveJob(ctx, next, row.Revision); err != nil {
		return result, err
	}
	for _, reader := range readers {
		readCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		err = waitRecord(readCtx, reader, target, job.ID, grant, row.Revision+1)
		cancel()
		if err != nil {
			return result, err
		}
	}
	if err := a.Validate(ctx, grant); err != nil {
		return result, err
	}
	released = true
	if err := a.Release(ctx, grant); err != nil {
		return result, err
	}
	// 승인 권한이 없으므로 이 호출은 저장소의 SQL 실행 전에 거부되어야 합니다.
	denied := target
	denied.Name = "denied-validation-" + nonce
	if e := writer.SaveTarget(ctx, denied); !errors.Is(e, leadership.ErrNotLeader) {
		return result, fmt.Errorf("반납한 권한의 쓰기 차단을 확인하지 못했습니다")
	}
	return Report{Target: name, JobID: job.ID, Generation: grant.Generation, Nodes: 3, Released: true, WriteBlocked: true, Note: "실제 백업이 아닌 연결 시험입니다. 시험 작업은 실패 종료 상태로 보관하며 MySQL/Jenkins 대상·Cinder·서비스는 변경하지 않습니다."}, nil
}

func waitRecord(ctx context.Context, reader Reader, target config.Target, id string, g leadership.Grant, revision uint64) error {
	for {
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("세 DB 노드에서 같은 시험 기록을 확인하지 못했습니다")
		}
		t, te := reader.GetTarget(ctx, target.Name, 1)
		j, je := reader.GetJob(ctx, id)
		if te == nil && je == nil {
			if t.Name == target.Name && t.Version == 1 && !t.Automatic && t.VolumeID == "" && j.Job.ID == id && j.Job.Target == target.Name && j.Job.State == backupjob.Failed && !j.Job.ResumeRequired && j.Job.Owner == g.Owner && j.Job.Generation == g.Generation && j.Revision == revision {
				return nil
			}
			return fmt.Errorf("DB 노드의 시험 기록 내용이 일치하지 않습니다")
		}
		if te != nil && !errors.Is(te, statestore.ErrNotFound) {
			return te
		}
		if je != nil && !errors.Is(je, statestore.ErrNotFound) {
			return je
		}
		timer := time.NewTimer(200 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			return fmt.Errorf("시험 기록 조회 제한시간 초과")
		case <-timer.C:
		}
	}
}
