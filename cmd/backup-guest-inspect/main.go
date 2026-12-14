package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/user"
	"path/filepath"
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
	target := servicecontrol.GuestTarget{Name: "jenkins", Container: "jenkins", Mount: "/var/lib/jenkins", UUID: "df100d80-7a3e-4141-a738-dd05be347cf8", Filesystem: "ext4", Device: "/dev/vdb"}
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	sshDirectory := filepath.Join(home, "volume-backup-manager-coordinator", "ssh")
	result, err := servicecontrol.InspectGuest(ctx, target, servicecontrol.SSHRunner{Destination: "ubuntu@10.20.0.130", IdentityFile: filepath.Join(sshDirectory, "id_ed25519"), KnownHostsFile: filepath.Join(sshDirectory, "known_hosts")})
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
