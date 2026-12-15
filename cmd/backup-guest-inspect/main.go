package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/user"

	"time"
	"volume-backup-manager/internal/servicecontrol"
)

func run() error {
	if len(os.Args) != 1 {
		return fmt.Errorf("이 검증 도구는 추가 명령 인자를 받지 않습니다")
	}
	if os.Geteuid() == 0 {
		return fmt.Errorf("root 대신 실제 관리기 사용자로 실행하십시오")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	target, runner, err := servicecontrol.LoadJenkinsGuestFromHome()
	if err != nil {
		return err
	}
	result, err := servicecontrol.InspectGuest(ctx, target, runner)
	if err != nil {
		return err
	}
	hostname, err := os.Hostname()
	if err != nil {
		return fmt.Errorf("실행 호스트 조회 실패")
	}
	identity, err := user.Current()
	if err != nil {
		return fmt.Errorf("실행 사용자 조회 실패")
	}
	encoder := json.NewEncoder(os.Stdout)
	encoder.SetIndent("", "  ")
	return encoder.Encode(struct {
		Host   string                          `json:"관리기_호스트"`
		User   string                          `json:"실행_사용자"`
		Result servicecontrol.GuestObservation `json:"조회"`
	}{hostname, identity.Username, result})
}
func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "게스트 조회 실패:", err)
		os.Exit(1)
	}
}
