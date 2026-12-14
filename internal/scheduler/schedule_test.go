package scheduler

import (
	"testing"
	"time"
	"volume-backup-manager/internal/config"
)

func at(value string) time.Time {
	result, err := time.Parse(time.RFC3339, value)
	if err != nil {
		panic(err)
	}
	return result
}
func ready() config.Target {
	target := config.Defaults()[0]
	target.VolumeID = "모의볼륨"
	target.Preparation = "모의절차"
	target.Automatic = true
	target.FullTime = "02:00"
	target.IncrementalTime = "02:00"
	return target
}
func TestMondayHasFullOnly(t *testing.T) {
	s, err := Due(ready(), at("2026-11-15T23:00:00+09:00"), at("2026-11-16T03:00:00+09:00"))
	if err != nil || s == nil || s.Kind != "full" {
		t.Fatalf("전체백업이 아닙니다: %v %v", s, err)
	}
}
func TestDailyIncrementalAndMissedFullPriority(t *testing.T) {
	s, err := Due(ready(), at("2026-11-16T03:00:00+09:00"), at("2026-11-18T03:00:00+09:00"))
	if err != nil || s == nil || s.Kind != "incremental" || s.At.Day() != 18 {
		t.Fatalf("누락 증분을 한 건으로 계산하지 못했습니다: %v %v", s, err)
	}
	s, err = Due(ready(), at("2026-11-15T03:00:00+09:00"), at("2026-11-18T03:00:00+09:00"))
	if err != nil || s == nil || s.Kind != "full" {
		t.Fatalf("누락 전체 우선 실패: %v %v", s, err)
	}
}
func TestDisabledAndConsumedSlot(t *testing.T) {
	target := config.Defaults()[0]
	if s, err := Due(target, time.Time{}, time.Now()); err != nil || s != nil {
		t.Fatal("비활성 일정 실행")
	}
	checked := at("2026-11-16T02:00:00+09:00")
	if s, err := Due(ready(), checked, checked.Add(time.Minute)); err != nil || s != nil {
		t.Fatal("처리한 시각을 다시 선택")
	}
}
