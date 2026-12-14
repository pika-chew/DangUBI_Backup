package servicecontrol

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"
	"volume-backup-manager/internal/backupjob"
)

type journalData struct{ record *backupjob.ServiceControl }
type fakeJournal struct {
	data              *journalData
	allowed, failSave bool
}

func (j *fakeJournal) Check(context.Context) error {
	if !j.allowed {
		return fmt.Errorf("권한 없음")
	}
	return nil
}
func copyRecord(r *backupjob.ServiceControl) *backupjob.ServiceControl {
	if r == nil {
		return nil
	}
	data, _ := json.Marshal(r)
	var result backupjob.ServiceControl
	json.Unmarshal(data, &result)
	return &result
}
func (j *fakeJournal) Load(ctx context.Context) (*backupjob.ServiceControl, error) {
	if e := j.Check(ctx); e != nil {
		return nil, e
	}
	return copyRecord(j.data.record), nil
}
func (j *fakeJournal) Save(ctx context.Context, r *backupjob.ServiceControl) error {
	if e := j.Check(ctx); e != nil {
		return e
	}
	if j.failSave {
		return fmt.Errorf("저장 실패")
	}
	j.data.record = copyRecord(r)
	return nil
}

type fakeGuest struct {
	uuid               string
	running, frozen    bool
	units              map[string]string
	requests           []string
	ambiguous, pending string
}

func (g *fakeGuest) Run(_ context.Context, args ...string) ([]byte, error) {
	switch args[0] {
	case "findmnt":
		return []byte(fmt.Sprintf(`{"filesystems":[{"source":"/dev/vdb","fstype":"ext4","uuid":%q,"target":"/var/lib/jenkins"}]}`, g.uuid)), nil
	case "docker":
		return json.Marshal([]any{map[string]any{"ID": "container-id", "State": map[string]any{"Running": g.running, "Health": map[string]string{"Status": "healthy"}}, "Mounts": []any{map[string]any{"Source": "/var/lib/jenkins", "Destination": "/var/jenkins_home", "RW": true}}}})
	case "systemd-run":
		unit := strings.TrimPrefix(args[2], "--unit=")
		g.requests = append(g.requests, unit)
		phase := ""
		for _, name := range []string{"stop", "sync", "freeze", "thaw", "start"} {
			if strings.HasSuffix(unit, "-"+name+".service") {
				phase = name
			}
		}
		g.units[unit] = "done"
		if phase == g.pending {
			g.units[unit] = "pending"
		} else {
			switch phase {
			case "stop":
				g.running = false
			case "freeze":
				g.frozen = true
			case "thaw":
				g.frozen = false
			case "start":
				g.running = true
			}
		}
		if phase == g.ambiguous {
			return nil, fmt.Errorf("응답 단절")
		}
		return nil, nil
	case "systemctl":
		switch g.units[args[2]] {
		case "done":
			return []byte("LoadState=loaded\nActiveState=active\nSubState=exited\nResult=success\nExecMainStatus=0\n"), nil
		case "pending":
			return []byte("LoadState=loaded\nActiveState=activating\nSubState=start\nResult=success\nExecMainStatus=0\n"), nil
		default:
			return []byte("LoadState=not-found\n"), nil
		}
	}
	return nil, fmt.Errorf("예상하지 못한 명령")
}
func fixture(t *testing.T, g *fakeGuest, j *fakeJournal, generation int64) *JenkinsController {
	t.Helper()
	c, e := NewJenkinsController(GuestTarget{Name: "jenkins", Container: "jenkins", Mount: "/var/lib/jenkins", UUID: "fs-uuid", Filesystem: "ext4", Device: "/dev/vdb", OperationID: "job-1", Generation: generation}, g, j)
	if e != nil {
		t.Fatal(e)
	}
	return c
}
func prepared(t *testing.T) (*JenkinsController, *fakeGuest, *fakeJournal) {
	g := &fakeGuest{uuid: "fs-uuid", running: true, units: map[string]string{}}
	j := &fakeJournal{data: &journalData{}, allowed: true}
	c := fixture(t, g, j, 1)
	if e := c.PrepareControl(context.Background(), "jenkins"); e != nil {
		t.Fatal(e)
	}
	return c, g, j
}
func TestJenkinsTakeoverResumesFromSharedRecord(t *testing.T) {
	old, g, j := prepared(t)
	ctx := context.Background()
	if e := old.Stop(ctx, "jenkins"); e != nil {
		t.Fatal(e)
	}
	if e := old.Flush(ctx, "jenkins"); e != nil {
		t.Fatal(e)
	}
	if !g.frozen || g.running {
		t.Fatal("동결 준비 오류")
	}
	j.allowed = false
	nextJournal := &fakeJournal{data: j.data, allowed: true}
	next := fixture(t, g, nextJournal, 2)
	if e := next.Resume(ctx, "jenkins"); e != nil {
		t.Fatal(e)
	}
	if e := next.Healthy(ctx, "jenkins"); e != nil {
		t.Fatal(e)
	}
	if e := next.CompleteControl(ctx, "jenkins"); e != nil {
		t.Fatal(e)
	}
	if g.frozen || !g.running || nextJournal.data.record.Generation != 2 || len(g.requests) != 5 {
		t.Fatal("인계 후 재개 오류")
	}
	count := len(g.requests)
	if old.Stop(ctx, "jenkins") == nil || count != len(g.requests) {
		t.Fatal("구 Active 제어 허용")
	}
}
func TestAmbiguousStopUsesExistingUnitWithoutResending(t *testing.T) {
	old, g, j := prepared(t)
	g.ambiguous = "stop"
	ctx := context.Background()
	if old.Stop(ctx, "jenkins") == nil {
		t.Fatal("응답 단절 무시")
	}
	next := fixture(t, g, j, 2)
	if e := next.Resume(ctx, "jenkins"); e != nil {
		t.Fatal(e)
	}
	if len(g.requests) != 2 || !g.running {
		t.Fatal("기존 stop 결과 대신 재요청")
	}
}
func TestPendingStopBlocksStartAndFreeze(t *testing.T) {
	old, g, j := prepared(t)
	g.ambiguous = "stop"
	g.pending = "stop"
	if old.Stop(context.Background(), "jenkins") == nil {
		t.Fatal("대기 무시")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Millisecond)
	defer cancel()
	next := fixture(t, g, j, 2)
	if next.Resume(ctx, "jenkins") == nil {
		t.Fatal("미완료 종료 이후 재개 허용")
	}
	if len(g.requests) != 1 {
		t.Fatal("늦은 종료 요청을 대조하기 전 추가 변경")
	}
}
func TestMissingUnitDoesNotMeanRequestWasNotSent(t *testing.T) {
	old, g, j := prepared(t)
	g.ambiguous = "stop"
	old.Stop(context.Background(), "jenkins")
	g.units = map[string]string{}
	if fixture(t, g, j, 2).Resume(context.Background(), "jenkins") == nil || len(g.requests) != 1 {
		t.Fatal("미접수 추정 재요청")
	}
}
func TestJenkinsWrongUUIDAndSaveFailureBlockMutations(t *testing.T) {
	c, g, j := prepared(t)
	g.uuid = "other"
	if c.Stop(context.Background(), "jenkins") == nil || len(g.requests) != 0 {
		t.Fatal("다른 볼륨 변경")
	}
	g.uuid = "fs-uuid"
	j.failSave = true
	if c.Stop(context.Background(), "jenkins") == nil || len(g.requests) != 0 {
		t.Fatal("선기록 실패 후 변경")
	}
}

func TestAmbiguousFreezeIsReconciledBeforeThawAndStart(t *testing.T) {
	old, g, j := prepared(t)
	ctx := context.Background()
	if e := old.Stop(ctx, "jenkins"); e != nil {
		t.Fatal(e)
	}
	g.ambiguous = "freeze"
	if old.Flush(ctx, "jenkins") == nil || !g.frozen {
		t.Fatal("실제 동결 후 응답 단절 미재현")
	}
	next := fixture(t, g, j, 2)
	if e := next.Resume(ctx, "jenkins"); e != nil {
		t.Fatal(e)
	}
	if g.frozen || !g.running || len(g.requests) != 5 {
		t.Fatal("기존 동결 대조·해제·재개 오류")
	}
	if e := next.Resume(ctx, "jenkins"); e != nil || len(g.requests) != 5 {
		t.Fatal("완료된 재개 명령 재생성")
	}
}

func TestPendingFreezeBlocksResumeUntilItActuallyCompletes(t *testing.T) {
	old, g, j := prepared(t)
	if e := old.Stop(context.Background(), "jenkins"); e != nil {
		t.Fatal(e)
	}
	g.pending = "freeze"
	g.ambiguous = "freeze"
	if old.Flush(context.Background(), "jenkins") == nil {
		t.Fatal("동결 응답 단절 무시")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Millisecond)
	defer cancel()
	if fixture(t, g, j, 2).Resume(ctx, "jenkins") == nil || len(g.requests) != 3 {
		t.Fatal("뒤늦은 동결 가능성 중 재시작")
	}
	phase := j.data.record.Phases["freeze"]
	g.units[phase.Unit] = "done"
	g.frozen = true
	if e := fixture(t, g, j, 2).Resume(context.Background(), "jenkins"); e != nil || g.frozen || !g.running || len(g.requests) != 5 {
		t.Fatal("기존 명령 완료 후 재개 오류", e)
	}
}

func TestHealthyCannotClearAnUnresolvedStop(t *testing.T) {
	old, g, j := prepared(t)
	g.ambiguous = "stop"
	g.pending = "stop"
	old.Stop(context.Background(), "jenkins")
	// 아직 실행 중이며 healthy 응답이어도 늦은 stop이 남아 있으면 재개 완료가 아닙니다.
	next := fixture(t, g, j, 2)
	if next.Healthy(context.Background(), "jenkins") == nil || next.CompleteControl(context.Background(), "jenkins") == nil {
		t.Fatal("미해결 종료를 정상 재개로 처리")
	}
}
