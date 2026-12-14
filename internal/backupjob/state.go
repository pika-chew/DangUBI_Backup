// Package backupjob은 백업 단계와 실패 후 복구 판단을 정의합니다.
package backupjob

import "fmt"

type State string

const (
	Queued         State = "대기"
	Checking       State = "준비확인"
	Stopping       State = "정상종료"
	Snapshotting   State = "스냅샷생성"
	Resuming       State = "서비스재개"
	BackingUp      State = "백업생성"
	Verifying      State = "검증"
	Complete       State = "완료"
	Failed         State = "실패"
	NeedsCheck     State = "확인필요"
	RecoveryNeeded State = "복구필요"
)

type Job struct {
	CreatedAtUnix        int64
	ScheduledAtUnix      int64
	Notifications        map[string]string
	Manual               bool
	Hold                 bool
	FreezeDeadline       int64
	BackupDeadline       int64
	ServiceControl       *ServiceControl
	ID                   string
	Target               string
	SlotKey              string
	ConfigVersion        int
	State                State
	BackupID             string
	SnapshotID           string
	SnapshotRequested    bool
	BackupRequested      bool
	CinderVolumeID       string
	CinderIncremental    bool
	ResumeRequired       bool
	ServiceStopRequested bool
	FailurePending       bool
	Owner                string
	Generation           int64
}

// Step은 관측 결과를 반영하는 순수 함수입니다. 서비스나 API를 호출하지 않습니다.
func Step(j Job, event string, active bool) (Job, error) {
	if !active {
		return j, fmt.Errorf("Active 권한이 없어 진행할 수 없습니다")
	}
	if j.State == Complete || j.State == Failed || j.State == RecoveryNeeded || j.State == NeedsCheck {
		return j, fmt.Errorf("종료 또는 확인 대기 작업은 실제 상태 대조 없이 진행할 수 없습니다")
	}
	if event == "결과불명" {
		j.State = NeedsCheck
		return j, nil
	}
	if event == "실패" {
		if j.ResumeRequired {
			j.FailurePending = true
			j.State = Resuming
		} else {
			j.State = Failed
		}
		return j, nil
	}
	switch {
	case j.State == Queued && event == "시작":
		j.State = Checking
	case j.State == Checking && event == "준비완료":
		// 이 상태와 작업별 제어 요청을 DB에 저장한 뒤 종료를 요청합니다. 새 Active가 이력으로 재개합니다.
		j.ResumeRequired = true
		j.State = Stopping
	case j.State == Stopping && event == "종료와쓰기반영확인":
		j.State = Snapshotting
	case j.State == Snapshotting && event == "스냅샷완료":
		if j.SnapshotID == "" {
			return j, fmt.Errorf("완료된 스냅샷 식별자가 필요합니다")
		}
		j.State = Resuming
	case j.State == Resuming && event == "재개확인":
		j.ResumeRequired = false
		if j.FailurePending {
			j.State = Failed
		} else {
			j.State = BackingUp
		}
	case j.State == Resuming && event == "재개실패":
		j.State = RecoveryNeeded
	case j.State == BackingUp && event == "접수확인":
		if j.BackupID == "" {
			return j, fmt.Errorf("백업 식별자가 필요합니다")
		}
	case j.State == BackingUp && event == "생성완료":
		if j.BackupID == "" {
			return j, fmt.Errorf("백업 식별자가 필요합니다")
		}
		j.State = Verifying
	case j.State == Verifying && event == "검증완료":
		j.State = Complete
	default:
		return j, fmt.Errorf("허용되지 않은 상태 전환입니다: %s / %s", j.State, event)
	}
	return j, nil
}

// RetryAction은 생성 재시도와 상태 조회 재시도를 구분합니다.
func RetryAction(reason string) string {
	switch reason {
	case "미전송확정":
		return "생성제한재시도"
	case "토큰만료":
		return "제한재인증"
	case "조회실패", "시간초과", "접수불명":
		return "조회대조만"
	default:
		return "자동재시도없음"
	}
}

// Takeover는 실제 상태 대조 전 새 백업을 허용하지 않습니다.
func Takeover(j Job) string {
	if j.ResumeRequired {
		return "제어해제와서비스재개우선"
	}
	return "기존자원대조우선"
}
