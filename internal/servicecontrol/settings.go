package servicecontrol

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"volume-backup-manager/internal/config"
)

const JenkinsGuestFile = "jenkins-guest.private.json"

var filesystemUUID = regexp.MustCompile(`^[0-9a-fA-F]{8}(-[0-9a-fA-F]{4}){3}-[0-9a-fA-F]{12}$`)

func JenkinsGuestTarget(uuid string) GuestTarget {
	return GuestTarget{Name: "jenkins", Container: "jenkins", Mount: "/var/lib/jenkins", UUID: uuid, Filesystem: "ext4", Device: "/dev/vdb"}
}

func LoadJenkinsGuest(path string) (GuestTarget, SSHRunner, error) {
	var settings struct {
		Destination string `json:"destination"`
		UUID        string `json:"filesystem_uuid"`
	}
	if err := config.ReadJSON(path, true, &settings); err != nil {
		return GuestTarget{}, SSHRunner{}, fmt.Errorf("Jenkins 게스트 설정 파일과 권한을 확인하십시오: %w", err)
	}
	if !sshDestination.MatchString(settings.Destination) || !filesystemUUID.MatchString(settings.UUID) {
		return GuestTarget{}, SSHRunner{}, fmt.Errorf("Jenkins SSH 접속 주소와 파일시스템 UUID를 확인하십시오")
	}
	base, err := filepath.Abs(filepath.Dir(path))
	if err != nil {
		return GuestTarget{}, SSHRunner{}, err
	}
	return JenkinsGuestTarget(settings.UUID), SSHRunner{
		Destination:    settings.Destination,
		IdentityFile:   filepath.Join(base, "ssh", "id_ed25519"),
		KnownHostsFile: filepath.Join(base, "ssh", "known_hosts"),
	}, nil
}

func LoadJenkinsGuestFromHome() (GuestTarget, SSHRunner, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return GuestTarget{}, SSHRunner{}, err
	}
	return LoadJenkinsGuest(filepath.Join(home, "volume-backup-manager-coordinator", JenkinsGuestFile))
}
