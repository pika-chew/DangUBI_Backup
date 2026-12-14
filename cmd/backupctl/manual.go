package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"flag"
	"fmt"
	"io"
	"time"
	"volume-backup-manager/internal/config"
	"volume-backup-manager/internal/statestore"
)

func manualRun(args []string, out, errs io.Writer) int {
	fs := flag.NewFlagSet("run", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	database := fs.String("settings", "", "전용 DB 설정")
	connection := fs.String("connection", "", "대상 접속 설정")
	if fs.Parse(args) != nil || *database == "" || *connection == "" || fs.NArg() != 1 {
		fmt.Fprintln(errs, "사용법: backupctl run --settings <DB설정> --connection <접속설정> <대상>")
		return 2
	}
	c, err := config.LoadConnection(*connection)
	if err != nil {
		fmt.Fprintln(errs, err)
		return 1
	}
	targets, err := config.LoadTargets(c.TargetsFile)
	if err != nil {
		fmt.Fprintln(errs, err)
		return 1
	}
	var target config.Target
	for _, t := range targets {
		if t.Name == fs.Arg(0) {
			target = t
		}
	}
	if target.Name != "jenkins" || target.Preparation != "jenkins-stop-freeze" || target.Ready() != nil {
		fmt.Fprintln(errs, "현재 수동 실행은 준비된 Jenkins 전체 백업만 지원합니다")
		return 2
	}
	settings, err := statestore.LoadMariaDBSettings(*database)
	if err != nil {
		fmt.Fprintln(errs, err)
		return 1
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	store, err := statestore.OpenMariaDB(ctx, settings)
	if err != nil {
		fmt.Fprintln(errs, err)
		return 1
	}
	defer store.Close()
	var nonce [16]byte
	if _, err = rand.Read(nonce[:]); err != nil {
		return 1
	}
	id := "manual-" + hex.EncodeToString(nonce[:])
	// 커밋 결과가 끊겨도 이 ID로 기존 요청을 찾을 수 있게 먼저 출력합니다.
	fmt.Fprintln(out, "요청 작업 ID:", id)
	if err = store.QueueManual(ctx, target, id); err != nil {
		fmt.Fprintln(errs, err, "동일 요청을 재실행하기 전에 status로 등록 여부를 확인하십시오.")
		return 1
	}
	return boolCode(writeJSON(out, map[string]any{"작업_ID": id, "대상": target.Name, "상태": "대기", "안내": "Active 관리기가 전체 백업을 처리합니다. Jenkins가 일시 중단됩니다."}))
}
func boolCode(err error) int {
	if err != nil {
		return 1
	}
	return 0
}
