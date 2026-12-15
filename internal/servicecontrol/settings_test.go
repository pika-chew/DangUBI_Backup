package servicecontrol

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadJenkinsGuestUsesPrivateSettings(t *testing.T) {
	path := filepath.Join(t.TempDir(), JenkinsGuestFile)
	const uuid = "11111111-2222-4333-8444-555555555555"
	for _, destination := range []string{"ubuntu@guest.example.invalid", "-oProxyCommand=anything"} {
		content := []byte(`{"destination":"` + destination + `","filesystem_uuid":"` + uuid + `"}`)
		if err := os.WriteFile(path, content, 0600); err != nil {
			t.Fatal(err)
		}
		target, runner, err := LoadJenkinsGuest(path)
		if destination[0] == '-' {
			if err == nil {
				t.Fatal("SSH 옵션을 접속 주소로 허용했습니다")
			}
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		if target.UUID != uuid || runner.Destination != destination {
			t.Fatal("비공개 게스트 설정이 적용되지 않았습니다")
		}
		if runner.KnownHostsFile != filepath.Join(filepath.Dir(path), "ssh", "known_hosts") {
			t.Fatal("기존 호스트키 파일 경로가 달라졌습니다")
		}
	}
}
