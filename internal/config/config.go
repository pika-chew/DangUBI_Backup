// Package config은 대상별 백업 정책을 정의합니다.
package config

import (
	"fmt"
	"time"
)

type Retention struct {
	FullCount int `json:"full_count,omitempty"`
	Days      int `json:"days,omitempty"`
}

type Target struct {
	Name            string       `json:"name"`
	VolumeID        string       `json:"volume_id"`
	Method          string       `json:"method"`
	Version         int          `json:"version"`
	Automatic       bool         `json:"automatic"`
	Timezone        string       `json:"timezone"`
	FullWeekday     time.Weekday `json:"full_weekday"`
	FullTime        string       `json:"full_time"`
	Incremental     bool         `json:"incremental"`
	IncrementalTime string       `json:"incremental_time"`
	Preparation     string       `json:"preparation"`
	Retention       Retention    `json:"retention"`
}

func (t Target) Validate() error {
	if t.Name == "" || t.Version < 1 || t.Method != "cinder" {
		return fmt.Errorf("대상 이름·설정 버전·백업 방법을 확인하십시오")
	}
	if _, err := time.LoadLocation(t.Timezone); err != nil {
		return fmt.Errorf("시간대가 올바르지 않습니다")
	}
	if t.FullWeekday < time.Sunday || t.FullWeekday > time.Saturday {
		return fmt.Errorf("전체백업 요일이 올바르지 않습니다")
	}
	for _, value := range []string{t.FullTime, t.IncrementalTime} {
		if value != "" {
			if _, err := time.Parse("15:04", value); err != nil {
				return fmt.Errorf("시각은 HH:MM 형식이어야 합니다")
			}
		}
	}
	if !t.Incremental && t.IncrementalTime != "" {
		return fmt.Errorf("증분 미사용 대상에 증분 시각이 설정됐습니다")
	}
	r := t.Retention
	if r.FullCount < 0 || r.Days < 0 || (r.FullCount > 0 && r.Days > 0) {
		return fmt.Errorf("보존 개수와 기간 중 하나를 지정하십시오")
	}
	if t.Automatic {
		if err := t.Ready(); err != nil {
			return err
		}
		if t.FullTime == "" || (t.Incremental && t.IncrementalTime == "") {
			return fmt.Errorf("실행 시각 미정: 자동 실행을 활성화할 수 없습니다")
		}
	}
	return nil
}

// Ready는 수동 실행에 필요한 준비도 검사합니다. 보존 미설정은 삭제 비활성입니다.
func (t Target) Ready() error {
	if t.VolumeID == "" || t.Preparation == "" {
		return fmt.Errorf("볼륨 또는 중지·재개 절차가 미정입니다")
	}
	return nil
}

func Defaults() []Target {
	return []Target{
		{Name: "mysql", Method: "cinder", Version: 1, Timezone: "Asia/Seoul", FullWeekday: time.Monday, Incremental: true, Retention: Retention{FullCount: 4}},
		{Name: "jenkins", VolumeID: "728fa881-579f-4f21-9109-70d2b5d0d926", Method: "cinder", Version: 1, Timezone: "Asia/Seoul", FullWeekday: time.Saturday, Retention: Retention{Days: 14}},
	}
}
