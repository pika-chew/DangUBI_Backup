package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"strings"
	"time"
	"unicode/utf8"
	"volume-backup-manager/internal/backupjob"
	"volume-backup-manager/internal/statestore"
)

// 조회 경로에는 저장·실행 권한 메서드를 노출하지 않습니다.
type historyReader interface {
	ListJobs(context.Context, string) ([]statestore.JobRecord, error)
	ListBackups(context.Context, string) ([]statestore.StoredBackup, error)
	Close() error
}
type historyFactory func(context.Context, statestore.MariaDBSettings) (historyReader, error)

func newHistoryReader(ctx context.Context, s statestore.MariaDBSettings) (historyReader, error) {
	return statestore.OpenMariaDB(ctx, s)
}

type jobView struct {
	Notifications   map[string]string `json:"알림_전송,omitempty"`
	ScheduledAtUnix int64             `json:"예약_시각_Unix,omitempty"`
	Hold            bool              `json:"자동진행_보류"`
	ID              string            `json:"작업_ID"`
	State           backupjob.State   `json:"상태"`
	ConfigVersion   int               `json:"설정_버전"`
	VolumeID        string            `json:"원본_볼륨_ID"`
	SnapshotID      string            `json:"스냅샷_ID"`
	BackupID        string            `json:"백업_ID"`
	ResumeRequired  bool              `json:"서비스_재개_필요"`
	Revision        uint64            `json:"저장_버전"`
}
type backupView struct {
	PruneState      string    `json:"보존_정리"`
	SnapshotCleanup string    `json:"임시_스냅샷_정리"`
	ID              string    `json:"백업_ID"`
	JobID           string    `json:"작업_ID"`
	VolumeID        string    `json:"원본_볼륨_ID"`
	SnapshotID      string    `json:"스냅샷_ID"`
	DataTime        time.Time `json:"데이터_시점"`
	State           string    `json:"저장된_Cinder_상태"`
	Incremental     *bool     `json:"증분_여부"`
	ParentID        *string   `json:"부모_ID"`
	Verification    string    `json:"검증_결과"`
	RestoreVerified bool      `json:"복구_검증_완료"`
}

func queryHistory(args []string, out, errs io.Writer, factory historyFactory) int {
	fs := flag.NewFlagSet(args[0], flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	path := fs.String("settings", "", "전용 DB 접속 설정")
	if fs.Parse(args[1:]) != nil || *path == "" || fs.NArg() != 1 {
		fmt.Fprintln(errs, "사용법: backupctl status/list --settings <전용DB설정> <대상>")
		return 2
	}
	target := fs.Arg(0)
	if target == "" || !utf8.ValidString(target) || utf8.RuneCountInString(target) > 128 || strings.TrimSpace(target) != target || strings.ContainsAny(target, "\x00\r\n") {
		fmt.Fprintln(errs, "대상 이름이 올바르지 않습니다")
		return 2
	}
	settings, err := statestore.LoadMariaDBSettings(*path)
	if err != nil {
		fmt.Fprintln(errs, err)
		return 1
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(settings.TimeoutSeconds)*time.Second)
	defer cancel()
	reader, err := factory(ctx, settings)
	if err != nil {
		fmt.Fprintln(errs, "관리기 이력 저장소에 연결하지 못했습니다")
		return 1
	}
	closed := false
	defer func() {
		if !closed {
			reader.Close()
		}
	}()
	var payload any
	if args[0] == "status" {
		rows, e := reader.ListJobs(ctx, target)
		if e != nil {
			fmt.Fprintln(errs, "관리기 작업 이력을 조회하지 못했습니다")
			return 1
		}
		jobs := []jobView{}
		for _, r := range rows {
			j := r.Job
			if j.Target != target {
				fmt.Fprintln(errs, "조회 대상이 일치하지 않습니다")
				return 1
			}
			jobs = append(jobs, jobView{j.Notifications, j.ScheduledAtUnix, j.Hold, j.ID, j.State, j.ConfigVersion, j.CinderVolumeID, j.SnapshotID, j.BackupID, j.ResumeRequired, r.Revision})
		}
		payload = struct {
			Target string    `json:"대상"`
			Source string    `json:"조회_기준"`
			Note   string    `json:"안내"`
			Jobs   []jobView `json:"작업"`
		}{target, "관리기 DB 저장 이력", "실시간 서비스 상태와 Active 상태를 조회하지 않습니다. 빈 목록은 해당 대상의 저장 이력이 없다는 뜻입니다.", jobs}
	} else {
		rows, e := reader.ListBackups(ctx, target)
		if e != nil {
			fmt.Fprintln(errs, "관리기 백업 이력을 조회하지 못했습니다")
			return 1
		}
		backups := []backupView{}
		for _, r := range rows {
			b := r.Backup
			if b.Target != target {
				fmt.Fprintln(errs, "조회 대상이 일치하지 않습니다")
				return 1
			}
			verification := b.Verification
			if verification == "" {
				verification = "미기록·복구 검증 여부 확인 필요"
			}
			backups = append(backups, backupView{b.PruneState, b.SnapshotCleanup, b.ID, b.JobID, b.VolumeID, b.SnapshotID, b.DataTime, b.State, b.Incremental, b.ParentID, verification, b.RestoreVerified && b.Verification == statestore.RestoreVerificationPassed})
		}
		payload = struct {
			Target  string       `json:"대상"`
			Source  string       `json:"조회_기준"`
			Note    string       `json:"안내"`
			Backups []backupView `json:"백업"`
		}{target, "관리기 DB 저장 이력", "저장 당시의 상태입니다. 메타데이터 검증은 복구 검증을 뜻하지 않으며 null은 정보 미제공입니다.", backups}
	}
	if e := reader.Close(); e != nil {
		closed = true
		fmt.Fprintln(errs, "관리기 이력 연결을 종료하지 못했습니다")
		return 1
	}
	closed = true
	if writeJSON(out, payload) != nil {
		return 1
	}
	return 0
}
