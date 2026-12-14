package retention

import (
	"reflect"
	"testing"
	"time"
	"volume-backup-manager/internal/config"
)

func record(id, parent string, day int) Backup {
	return Backup{ID: id, Parent: parent, Scope: "시험범위", Verified: true, Created: time.Date(2026, 11, day, 0, 0, 0, 0, time.UTC)}
}
func TestFullCountKeepsCompleteChains(t *testing.T) {
	records := []Backup{record("a", "", 1), record("a1", "a", 2), record("a2", "a1", 3), record("b", "", 8), record("b1", "b", 9), record("c", "", 15)}
	p, err := Build("시험범위", records, config.Retention{FullCount: 2}, "c", time.Date(2026, 11, 16, 0, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(p.Candidates, []string{"a2", "a1", "a"}) {
		t.Fatalf("삭제 순서 또는 체인 보호 오류: %+v", p)
	}
	if !reflect.DeepEqual(p.Protected, []string{"b", "b1", "c"}) {
		t.Fatalf("전체 기준점의 증분을 보호하지 못함: %+v", p)
	}
}
func TestFourFullPolicy(t *testing.T) {
	records := []Backup{record("a", "", 1), record("b", "", 5), record("c", "", 9), record("d", "", 13), record("e", "", 17), record("e1", "e", 18)}
	p, err := Build("시험범위", records, config.Retention{FullCount: 4}, "e1", time.Date(2026, 11, 19, 0, 0, 0, 0, time.UTC))
	if err != nil || !reflect.DeepEqual(p.Candidates, []string{"a"}) {
		t.Fatalf("전체 네 개 보존 실패: %+v %v", p, err)
	}
}
func TestAgeNeverRemovesLastVerifiedBackup(t *testing.T) {
	p, err := Build("시험범위", []Backup{record("a", "", 1), record("b", "", 8)}, config.Retention{Days: 14}, "b", time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC))
	if err != nil || !reflect.DeepEqual(p.Protected, []string{"b"}) {
		t.Fatalf("마지막 정상 백업 소실: %+v %v", p, err)
	}
}
func TestRejectBrokenGraphAndScope(t *testing.T) {
	sets := [][]Backup{
		{record("a", "missing", 1)},
		{record("a", "b", 1), record("b", "a", 1)},
		{record("a", "", 1), record("a", "", 1)},
		{{ID: "a", Scope: "다른범위", Verified: true, Created: record("a", "", 1).Created}},
	}
	for _, records := range sets {
		if _, err := Build("시험범위", records, config.Retention{FullCount: 1}, "a", time.Now()); err == nil {
			t.Fatal("잘못된 체인으로 정리 허용")
		}
	}
}
func TestUnverifiedChildAndNoPolicyProtectData(t *testing.T) {
	unknown := record("b", "a", 2)
	unknown.Verified = false
	records := []Backup{record("a", "", 1), unknown, record("c", "", 3)}
	for _, policy := range []config.Retention{{FullCount: 1}, {}} {
		p, err := Build("시험범위", records, policy, "c", time.Now())
		if err != nil || len(p.Candidates) != 0 {
			t.Fatalf("미확인 자료 또는 미설정 보존 위반: %+v %v", p, err)
		}
	}
	if _, err := Build("시험범위", records, config.Retention{FullCount: 1}, "b", time.Now()); err == nil {
		t.Fatal("새 백업 미검증인데 정리 허용")
	}
}
