package statestore

import (
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"volume-backup-manager/internal/backupjob"
)

func job(id, slot string) backupjob.Job {
	return backupjob.Job{ID: id, Target: "시험대상", SlotKey: slot, ConfigVersion: 1, State: backupjob.Queued}
}
func TestConcurrentTargetClaim(t *testing.T) {
	m := NewMemory()
	var wg sync.WaitGroup
	var success atomic.Int32
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			if m.Create(job(fmt.Sprint(i), fmt.Sprint(i))) == nil {
				success.Add(1)
			}
		}(i)
	}
	wg.Wait()
	if success.Load() != 1 {
		t.Fatalf("동일 대상에 여러 작업 생성: %d", success.Load())
	}
}
func TestAmbiguousJobBlocksNextAndDuplicateSlot(t *testing.T) {
	m := NewMemory()
	j := job("a", "예약1")
	if err := m.Create(j); err != nil {
		t.Fatal(err)
	}
	j.State = backupjob.NeedsCheck
	if err := m.Save(j); err != nil {
		t.Fatal(err)
	}
	if m.Create(job("b", "예약2")) == nil {
		t.Fatal("미해결 대상에 다음 백업 허용")
	}
	j.State = backupjob.Complete
	if err := m.Save(j); err != nil {
		t.Fatal(err)
	}
	if m.Create(job("b", "예약1")) == nil {
		t.Fatal("같은 예약 중복 허용")
	}
	if err := m.Create(job("b", "예약2")); err != nil {
		t.Fatal(err)
	}
}
func TestConfigVersionImmutableAndReturnedCopy(t *testing.T) {
	m := NewMemory()
	j := job("a", "예약1")
	if err := m.Create(j); err != nil {
		t.Fatal(err)
	}
	j.ConfigVersion = 2
	if m.Save(j) == nil {
		t.Fatal("진행 작업 설정 버전 변경 허용")
	}
	items := m.List()
	items[0].Target = "수정"
	if m.List()[0].Target != "시험대상" {
		t.Fatal("조회 결과에서 저장 내용 변경")
	}
}

func TestOutstandingRecoveryCannotBeClosed(t *testing.T) {
	m := NewMemory()
	j := job("a", "예약1")
	if err := m.Create(j); err != nil {
		t.Fatal(err)
	}
	j.State = backupjob.Failed
	j.ResumeRequired = true
	if m.Save(j) == nil {
		t.Fatal("재개 의무를 남긴 채 종료했습니다")
	}
}
