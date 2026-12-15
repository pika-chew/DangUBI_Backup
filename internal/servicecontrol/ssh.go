package servicecontrol

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
)

var sshDestination = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_.-]*@[a-zA-Z0-9][a-zA-Z0-9.-]*$`)

type SSHRunner struct{ Destination, IdentityFile, KnownHostsFile string }

func (r SSHRunner) command(ctx context.Context, args ...string) (*exec.Cmd, error) {
	if !sshDestination.MatchString(r.Destination) || len(args) == 0 {
		return nil, fmt.Errorf("허용된 Jenkins 게스트가 아닙니다")
	}
	for _, path := range []string{r.IdentityFile, r.KnownHostsFile} {
		info, err := os.Lstat(path)
		if !filepath.IsAbs(path) || err != nil || !info.Mode().IsRegular() || (runtime.GOOS != "windows" && info.Mode().Perm()&0077 != 0) {
			return nil, fmt.Errorf("전용 SSH 키 또는 호스트키 파일을 확인하십시오")
		}
	}
	quote := func(value string) string { return "'" + strings.ReplaceAll(value, "'", "'\"'\"'") + "'" }
	tokens := make([]string, len(args))
	for i, value := range args {
		tokens[i] = quote(value)
	}
	command := exec.CommandContext(ctx, "ssh", "-F", "/dev/null", "-T", "-oBatchMode=yes", "-oStrictHostKeyChecking=yes", "-oConnectTimeout=5", "-oIdentitiesOnly=yes", "-oHostKeyAlgorithms=ssh-ed25519", "-oGlobalKnownHostsFile=/dev/null", "-oUserKnownHostsFile="+r.KnownHostsFile, "-i", r.IdentityFile, r.Destination, "sudo -n sh -s")
	command.Stdin = strings.NewReader("exec " + strings.Join(tokens, " ") + "\n")
	// systemd의 무인 실행과 같은 조건으로 확인하며, 전달된 SSH agent에 의존하지 않습니다.
	for _, value := range os.Environ() {
		if !strings.HasPrefix(value, "SSH_AUTH_SOCK=") && !strings.HasPrefix(value, "SSH_AGENT_PID=") {
			command.Env = append(command.Env, value)
		}
	}
	return command, nil
}

func (r SSHRunner) Run(ctx context.Context, args ...string) ([]byte, error) {
	command, err := r.command(ctx, args...)
	if err != nil {
		return nil, err
	}
	data, err := command.Output()
	if err != nil {
		return nil, fmt.Errorf("게스트 명령 실패 또는 결과 미확정")
	}
	return data, nil
}
