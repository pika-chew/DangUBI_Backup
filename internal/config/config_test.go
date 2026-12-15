package config

import "testing"

func TestDefaultsRemainDisabled(t *testing.T) {
	for _, target := range Defaults() {
		if err := target.Validate(); err != nil {
			t.Fatal(err)
		}
		if target.VolumeID != "" {
			t.Fatal("환경별 볼륨 ID가 기본값에 있습니다")
		}
		if target.Automatic || target.FullTime != "" || target.IncrementalTime != "" {
			t.Fatal("미정 시각을 활성화했습니다")
		}
		target.Automatic = true
		if target.Validate() == nil {
			t.Fatal("미준비 대상의 자동 실행을 허용했습니다")
		}
	}
}
func TestManualDoesNotRequireSchedule(t *testing.T) {
	target := Defaults()[1]
	target.VolumeID = "fixture-volume"
	target.Preparation = "모의절차"
	if err := target.Validate(); err != nil {
		t.Fatal(err)
	}
	if err := target.Ready(); err != nil {
		t.Fatal(err)
	}
}
func TestRejectConflictingRetentionAndInvalidClock(t *testing.T) {
	target := Defaults()[1]
	target.Retention.FullCount = 2
	if target.Validate() == nil {
		t.Fatal("보존 기준 중복 허용")
	}
	target = Defaults()[1]
	target.FullTime = "25:00"
	if target.Validate() == nil {
		t.Fatal("잘못된 시각 허용")
	}
}
