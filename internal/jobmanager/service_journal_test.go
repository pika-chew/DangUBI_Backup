package jobmanager

import (
	"context"
	"testing"
	"volume-backup-manager/internal/backupjob"
	"volume-backup-manager/internal/servicecontrol"
)

type journalWritingController struct {
	mockService
	journal    servicecontrol.ControlJournal
	generation int64
}

func (c *journalWritingController) PrepareControl(ctx context.Context, target string) error {
	return c.journal.Save(ctx, &backupjob.ServiceControl{OperationID: "j1", Target: target, ContainerID: "container1", Mount: "/var/lib/jenkins", UUID: "uuid", Device: "/dev/vdb", Generation: c.generation, Phases: map[string]backupjob.ServicePhase{}})
}
func TestServiceJournalUpdatesDoNotConflictWithParentStateSave(t *testing.T) {
	m, s, _, _ := serviceSetup(t)
	journal, e := m.ServiceJournal("j1")
	if e != nil {
		t.Fatal(e)
	}
	c := &journalWritingController{journal: journal, generation: m.grant.Generation}
	if e := m.ProcessService(context.Background(), "j1", c); e != nil {
		t.Fatal(e)
	}
	row := s.records["j1"]
	if row.Job.State != backupjob.Snapshotting || row.Job.ServiceControl == nil || row.Job.ServiceControl.ContainerID != "container1" {
		t.Fatal("상태 저장이 제어 이력을 덮어씀")
	}
}
func TestServiceJournalDeniesOldAuthorityAndReturnsCopies(t *testing.T) {
	m, s, a, _ := serviceSetup(t)
	r := s.records["j1"]
	r.Job.ResumeRequired = true
	r.Job.State = backupjob.RecoveryNeeded
	s.records["j1"] = r
	journal, e := m.ServiceJournal("j1")
	if e != nil {
		t.Fatal(e)
	}
	ctx := context.Background()
	record := &backupjob.ServiceControl{OperationID: "j1", Target: "mysql", ContainerID: "container", Generation: m.grant.Generation, Phases: map[string]backupjob.ServicePhase{}}
	if e := journal.Save(ctx, record); e != nil {
		t.Fatal(e)
	}
	copy, e := journal.Load(ctx)
	if e != nil {
		t.Fatal(e)
	}
	copy.ContainerID = "other"
	if s.records["j1"].Job.ServiceControl.ContainerID != "container" {
		t.Fatal("미저장 객체가 DB 이력 변경")
	}
	a.valid = false
	if journal.Save(ctx, record) == nil || journal.Check(ctx) == nil {
		t.Fatal("권한 없는 기록 변경")
	}
}
