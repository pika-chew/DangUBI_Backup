// Package scheduler은 실제 실행 없이 예정 작업을 계산합니다.
package scheduler

import (
	"fmt"
	"time"
	"volume-backup-manager/internal/config"
)

type Slot struct {
	Target string
	Kind   string
	At     time.Time
}

// Key에는 설정 버전을 넣지 않아 같은 예정 작업의 설정 변경 중복을 막습니다.
func (s Slot) Key() string {
	return fmt.Sprintf("%s/%s/%s", s.Target, s.Kind, s.At.UTC().Format(time.RFC3339))
}

// Due는 누락 실행을 몰아서 반환하지 않습니다. 미처리 전체가 있으면 우선 한 건을 반환합니다.
// 마지막 확인 시각은 영속 이력에서 제공해야 하며 결과만 보고 이를 전진시키면 안 됩니다.
func Due(t config.Target, checked, now time.Time) (*Slot, error) {
	if err := t.Validate(); err != nil {
		return nil, err
	}
	if !t.Automatic {
		return nil, nil
	}
	if checked.IsZero() || checked.After(now) {
		return nil, fmt.Errorf("마지막 확인 시각이 올바르지 않습니다")
	}
	loc, _ := time.LoadLocation(t.Timezone)
	start := checked.In(loc)
	// 장기 중단도 최근 한 주의 전체 기준점을 우선 확보합니다.
	if limit := now.In(loc).AddDate(0, 0, -7); start.Before(limit) {
		start = limit
	}
	day := time.Date(start.Year(), start.Month(), start.Day(), 0, 0, 0, 0, loc)
	var full, incremental *Slot
	for !day.After(now.In(loc)) {
		kind, clock := "incremental", t.IncrementalTime
		if day.Weekday() == t.FullWeekday {
			kind, clock = "full", t.FullTime
		} else if !t.Incremental {
			day = day.AddDate(0, 0, 1)
			continue
		}
		parsed, _ := time.Parse("15:04", clock)
		at := time.Date(day.Year(), day.Month(), day.Day(), parsed.Hour(), parsed.Minute(), 0, 0, loc)
		if at.After(checked) && !at.After(now) {
			s := &Slot{Target: t.Name, Kind: kind, At: at}
			if kind == "full" {
				full = s
			} else {
				incremental = s
			}
		}
		day = day.AddDate(0, 0, 1)
	}
	if full != nil {
		return full, nil
	}
	return incremental, nil
}
