// Package statestore은 작업 기록 저장 규약과 로컬 모의 저장소를 제공합니다.
package statestore

import (
	"fmt"
	"sort"
	"sync"
	"volume-backup-manager/internal/backupjob"
)

type Store interface {
	Create(backupjob.Job) error
	Save(backupjob.Job) error
	List() []backupjob.Job
}

type Memory struct {
	mu   sync.Mutex
	jobs map[string]backupjob.Job
}

func NewMemory() *Memory              { return &Memory{jobs: map[string]backupjob.Job{}} }
func terminal(s backupjob.State) bool { return s == backupjob.Complete || s == backupjob.Failed }
func (m *Memory) Create(j backupjob.Job) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if j.ID == "" || j.Target == "" || j.SlotKey == "" || j.ConfigVersion < 1 || j.State != backupjob.Queued {
		return fmt.Errorf("새 작업의 필수 정보 또는 초기 상태가 올바르지 않습니다")
	}
	for _, old := range m.jobs {
		if old.ID == j.ID || old.SlotKey == j.SlotKey {
			return fmt.Errorf("동일 요청이 이미 기록됐습니다")
		}
		if old.Target == j.Target && !terminal(old.State) {
			return fmt.Errorf("해당 대상에 미해결 작업이 있습니다")
		}
	}
	m.jobs[j.ID] = j
	return nil
}
func (m *Memory) Save(j backupjob.Job) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	old, ok := m.jobs[j.ID]
	if !ok || old.Target != j.Target || old.SlotKey != j.SlotKey || old.ConfigVersion != j.ConfigVersion {
		return fmt.Errorf("작업 식별 정보 또는 설정 버전 변경을 허용하지 않습니다")
	}
	if terminal(j.State) && j.ResumeRequired {
		return fmt.Errorf("서비스 재개가 필요한 작업을 종료 처리할 수 없습니다")
	}
	m.jobs[j.ID] = j
	return nil
}
func (m *Memory) List() []backupjob.Job {
	m.mu.Lock()
	defer m.mu.Unlock()
	var result []backupjob.Job
	for _, j := range m.jobs {
		result = append(result, j)
	}
	sort.Slice(result, func(i, j int) bool { return result[i].ID < result[j].ID })
	return result
}
