package servicecontrol

import (
	"context"
	"fmt"
)

type GuestObservation struct {
	ContainerID string `json:"컨테이너_ID"`
	Running     bool   `json:"실행중"`
	Health      string `json:"상태점검"`
	UUID        string `json:"파일시스템_UUID"`
	Device      string `json:"장치"`
	Mount       string `json:"마운트"`
	Matches     bool   `json:"대상_일치"`
	Note        string `json:"범위"`
}

// InspectGuest는 DB 기록·제어 명령 없이 현재 대상 식별자와 상태만 조회합니다.
func InspectGuest(ctx context.Context, target GuestTarget, runner GuestRunner) (GuestObservation, error) {
	var result GuestObservation
	if runner == nil || target.Container != "jenkins" || target.Mount != "/var/lib/jenkins" || target.Device != "/dev/vdb" || target.Filesystem != "ext4" || target.UUID == "" {
		return result, fmt.Errorf("조회 대상 설정이 올바르지 않습니다")
	}
	c := &JenkinsController{target: target, runner: runner}
	state, err := c.inspect(ctx)
	if err != nil {
		return result, err
	}
	health := "미제공"
	if state.State.Health != nil {
		health = state.State.Health.Status
	}
	return GuestObservation{ContainerID: state.ID, Running: state.State.Running, Health: health, UUID: target.UUID, Device: target.Device, Mount: target.Mount, Matches: true, Note: "읽기 전용: 중지·동결·재개·단발 서비스 생성·DB 변경 없음. 동결 해제 여부를 판정하는 검사는 아닙니다."}, nil
}
