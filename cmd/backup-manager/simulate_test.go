package main

import (
	"bytes"
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"volume-backup-manager/internal/backupjob"
)

func TestIntegratedSimulationScenarios(t *testing.T) {
	for _, name := range []string{"정상", "백업 응답 단절", "백업 생성 후 인계"} {
		r, e := simulationScenario(context.Background(), name)
		if e != nil {
			t.Fatal(name, e)
		}
		if r.SnapshotRequests != 1 || r.BackupRequests != 1 || len(r.Candidates) != 0 || len(r.Reasons) == 0 {
			t.Fatalf("생성 또는 보존 판단 오류: %+v", r)
		}
		if !reflect.DeepEqual(r.ServiceCalls, []string{"제어준비", "중지", "쓰기반영", "재개", "정상확인", "재개기록완료"}) {
			t.Fatal("서비스 순서 오류")
		}
		last := r.States[len(r.States)-1]
		if name == "백업 응답 단절" {
			if !r.NextBlocked || last != backupjob.NeedsCheck || r.HistoryCount != 0 {
				t.Fatal("응답 단절 후 진행 허용")
			}
		} else {
			if last != backupjob.Complete || r.HistoryCount != 1 || !reflect.DeepEqual(r.Protected, []string{"b1"}) {
				t.Fatal("완료 또는 이력 저장 오류")
			}
		}
	}
}
func TestSimulationJSONIncludesAllScenarios(t *testing.T) {
	var out bytes.Buffer
	if e := simulate(&out); e != nil {
		t.Fatal(e)
	}
	var result struct {
		Scope   string             `json:"실행_범위"`
		Results []simulationResult `json:"결과"`
	}
	if e := json.Unmarshal(out.Bytes(), &result); e != nil || len(result.Results) != 3 || !strings.Contains(result.Scope, "접속 없음") {
		t.Fatal("모의 실행 결과 형식 오류", e)
	}
}
