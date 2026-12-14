package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"volume-backup-manager/internal/statestore"
)

// DB 접속 점검은 일반 상태·백업 명령과 분리하며 쓰기 저장 메서드를 호출하지 않습니다.
func dbCheck(args []string, out, errs io.Writer) int {
	fs := flag.NewFlagSet("db-check", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	path := fs.String("settings", "", "전용 DB 접속 설정")
	if fs.Parse(args) != nil || *path == "" || fs.NArg() != 0 {
		fmt.Fprintln(errs, "사용법: backupctl db-check --settings <전용DB설정>")
		return 2
	}
	s, err := statestore.LoadMariaDBSettings(*path)
	if err != nil {
		fmt.Fprintln(errs, err)
		return 1
	}
	store, err := statestore.OpenMariaDB(context.Background(), s)
	if err != nil {
		fmt.Fprintln(errs, err)
		return 1
	}
	if err := store.Close(); err != nil {
		fmt.Fprintln(errs, err)
		return 1
	}
	if writeJSON(out, map[string]string{"확인": "전용 DB 접속·이름 확인 완료", "변경": "DB·계정·테이블·데이터 생성 또는 변경 없음", "범위": "스키마·권한 범위·Galera 정상성 검증은 별도"}) != nil {
		return 1
	}
	return 0
}
