package backupjob

import "testing"

func TestSnapshotFailureResumesService(t *testing.T) {
	j := Job{State: Snapshotting, ResumeRequired: true}
	j, err := Step(j, "실패", true)
	if err != nil || j.State != Resuming {
		t.Fatal("재개 단계 누락")
	}
	j, err = Step(j, "재개확인", true)
	if err != nil || j.State != Failed || j.ResumeRequired {
		t.Fatal("실패 작업이 백업 단계로 진행")
	}
}
func TestAmbiguousSubmissionAndAuthorityLoss(t *testing.T) {
	j := Job{State: BackingUp, BackupID: "모의백업"}
	result, err := Step(j, "결과불명", true)
	if err != nil || result.State != NeedsCheck || result.BackupID != j.BackupID {
		t.Fatal("접수 불명 정보 손실")
	}
	if _, err := Step(j, "생성완료", false); err == nil {
		t.Fatal("권한 없는 진행 허용")
	}
	for _, reason := range []string{"접수불명", "조회실패", "시간초과"} {
		if RetryAction(reason) != "조회대조만" {
			t.Fatal("모호한 요청의 생성 재시도 허용")
		}
	}
}
func TestTakeoverPrioritizesRecovery(t *testing.T) {
	if Takeover(Job{ResumeRequired: true}) != "제어해제와서비스재개우선" {
		t.Fatal("재개 우선순위 오류")
	}
}

func TestClosedAndUnresolvedJobsCannotAdvance(t *testing.T) {
	for _, state := range []State{Complete, Failed, NeedsCheck, RecoveryNeeded} {
		if _, err := Step(Job{State: state}, "실패", true); err == nil {
			t.Fatal("종료 또는 미해결 작업을 재진행했습니다")
		}
	}
}
func TestResumeFailureAndRequiredIDs(t *testing.T) {
	j, err := Step(Job{State: Resuming, ResumeRequired: true}, "재개실패", true)
	if err != nil || j.State != RecoveryNeeded || !j.ResumeRequired {
		t.Fatal("복구 필요 상태 누락")
	}
	if _, err := Step(Job{State: BackingUp}, "생성완료", true); err == nil {
		t.Fatal("백업 ID 없이 완료 허용")
	}
	if _, err := Step(Job{State: Snapshotting}, "스냅샷완료", true); err == nil {
		t.Fatal("스냅샷 ID 없이 완료 허용")
	}
}
