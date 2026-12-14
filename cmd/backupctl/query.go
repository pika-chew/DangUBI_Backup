package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"strings"
	"time"
	"volume-backup-manager/internal/cinder"
	"volume-backup-manager/internal/config"
	"volume-backup-manager/internal/openstackauth"
)

type readerFactory func(context.Context, config.Connection) (cinder.Reader, error)

func newReader(ctx context.Context, c config.Connection) (cinder.Reader, error) {
	a, err := openstackauth.New(openstackauth.Options{AuthURL: c.AuthURL, ProjectID: c.ProjectID, Region: c.Region, Interface: c.Interface, AllowHTTP: c.AllowHTTP, Credentials: openstackauth.FileCredentials(c.CredentialsFile)})
	if err != nil {
		return nil, err
	}
	return cinder.NewAuthenticatedReader(ctx, a, nil, 15*time.Second, c.AllowHTTP)
}
func writeJSON(w io.Writer, v any) error {
	e := json.NewEncoder(w)
	e.SetIndent("", "  ")
	return e.Encode(v)
}

type statusResult struct {
	Target  string         `json:"대상"`
	Source  string         `json:"조회_기준"`
	Status  string         `json:"볼륨_상태"`
	Volume  *cinder.Volume `json:"볼륨,omitempty"`
	Manager string         `json:"관리기_이력"`
}

func run(args []string, out, errs io.Writer, factory readerFactory) int {
	return runWithHistory(args, out, errs, factory, newHistoryReader)
}

func runWithHistory(args []string, out, errs io.Writer, factory readerFactory, history historyFactory) int {
	if len(args) > 0 && args[0] == "run" {
		return manualRun(args[1:], out, errs)
	}
	if len(args) > 0 && (args[0] == "status" || args[0] == "list") {
		for _, arg := range args[1:] {
			if arg == "--settings" || strings.HasPrefix(arg, "--settings=") {
				return queryHistory(args, out, errs, history)
			}
		}
	}
	if len(args) > 0 && args[0] == "db-check" {
		return dbCheck(args[1:], out, errs)
	}
	if len(args) == 1 && args[0] == "defaults" {
		if writeJSON(out, config.Defaults()) != nil {
			return 1
		}
		return 0
	}
	if len(args) == 0 || (args[0] != "status" && args[0] != "list") {
		fmt.Fprintln(errs, "지원 명령: defaults, db-check --settings <파일>, status/list --connection <파일> <대상>, status/list --settings <전용DB설정> <대상>")
		fmt.Fprintln(errs, "run --settings <DB설정> --connection <접속설정> <대상>: 수동 전체 백업 요청")
		return 2
	}
	fs := flag.NewFlagSet(args[0], flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	connectionPath := fs.String("connection", "", "접속 설정 JSON")
	if fs.Parse(args[1:]) != nil || *connectionPath == "" || fs.NArg() > 1 || (args[0] == "list" && fs.NArg() != 1) {
		fmt.Fprintln(errs, "접속 설정과 대상 인자를 확인하십시오. 옵션은 대상 이름보다 먼저 지정합니다.")
		return 2
	}
	c, err := config.LoadConnection(*connectionPath)
	if err != nil {
		fmt.Fprintln(errs, err)
		return 1
	}
	targets, err := config.LoadTargets(c.TargetsFile)
	if err != nil {
		fmt.Fprintln(errs, err)
		return 1
	}
	selected := targets
	if fs.NArg() == 1 {
		selected = nil
		for _, target := range targets {
			if target.Name == fs.Arg(0) {
				selected = append(selected, target)
			}
		}
		if len(selected) == 0 {
			fmt.Fprintln(errs, "등록되지 않은 대상입니다.")
			return 2
		}
	}
	if args[0] == "list" && selected[0].VolumeID == "" {
		fmt.Fprintln(errs, "대상 볼륨이 미설정입니다.")
		return 2
	}
	// 인증 전에 미설정 대상과 인자 오류를 처리합니다.
	needsReader := false
	for _, target := range selected {
		if target.VolumeID != "" {
			needsReader = true
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(c.TimeoutSeconds)*time.Second)
	defer cancel()
	var reader cinder.Reader
	if needsReader {
		reader, err = factory(ctx, c)
		if err != nil {
			fmt.Fprintln(errs, err)
			return 1
		}
	}
	if args[0] == "list" {
		items, err := reader.ListBackups(ctx, selected[0].VolumeID)
		if err != nil {
			fmt.Fprintln(errs, err)
			return 1
		}
		if items == nil {
			items = []cinder.Backup{}
		}
		result := struct {
			Target       string          `json:"대상"`
			Source       string          `json:"조회_기준"`
			Verification string          `json:"검증_기준"`
			Backups      []cinder.Backup `json:"백업"`
		}{selected[0].Name, "Cinder API", "available은 Cinder 완료 상태이며 복원 검증 완료를 뜻하지 않습니다", items}
		if writeJSON(out, result) != nil {
			return 1
		}
		return 0
	}
	var results []statusResult
	for _, target := range selected {
		r := statusResult{Target: target.Name, Source: "Cinder API", Status: "미설정", Manager: "Galera 이력 미연결: 마지막 성공·실패·서비스 상태는 제공하지 않습니다"}
		if target.VolumeID != "" {
			volume, err := reader.GetVolume(ctx, target.VolumeID)
			if err != nil {
				fmt.Fprintln(errs, err)
				return 1
			}
			r.Status = volume.Status
			r.Volume = &volume
		}
		results = append(results, r)
	}
	if writeJSON(out, results) != nil {
		return 1
	}
	return 0
}
