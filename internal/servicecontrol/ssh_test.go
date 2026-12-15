package servicecontrol

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSSHUsesOnlyDedicatedIdentityAndTrust(t *testing.T) {
	directory := t.TempDir()
	key, hosts := filepath.Join(directory, "key"), filepath.Join(directory, "hosts")
	for _, path := range []string{key, hosts} {
		if err := os.WriteFile(path, []byte("test"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("SSH_AUTH_SOCK", "unused-agent")
	t.Setenv("SSH_AGENT_PID", "123")
	runner := SSHRunner{Destination: "ubuntu@guest.example.invalid", IdentityFile: key, KnownHostsFile: hosts}
	command, err := runner.command(context.Background(), "findmnt", "/var/lib/jenkins")
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(command.Args, "\n")
	for _, required := range []string{"-oStrictHostKeyChecking=yes", "-oIdentitiesOnly=yes", "-oUserKnownHostsFile=" + hosts, key, "-oHostKeyAlgorithms=ssh-ed25519"} {
		if !strings.Contains(joined, required) {
			t.Fatalf("필수 SSH 조건 누락: %s", required)
		}
	}
	for _, value := range command.Env {
		if strings.HasPrefix(value, "SSH_AUTH_SOCK=") || strings.HasPrefix(value, "SSH_AGENT_PID=") {
			t.Fatal("agent 환경이 남았습니다")
		}
	}
}

func TestSSHRefusesMissingDedicatedFiles(t *testing.T) {
	runner := SSHRunner{Destination: "ubuntu@guest.example.invalid"}
	if _, err := runner.command(context.Background(), "true"); err == nil {
		t.Fatal("개인키 없는 실행을 허용했습니다")
	}
}
