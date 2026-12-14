package servicecontrol

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"time"
	"volume-backup-manager/internal/backupjob"
)

type GuestTarget struct {
	Name, Container, Mount, UUID, Filesystem, Device, OperationID string
	Generation                                                    int64
}
type GuestRunner interface {
	Run(context.Context, ...string) ([]byte, error)
}

// ControlJournal은 현재 관리기의 권한으로 DB에 기록합니다. VM에는 복구 감시기를 설치하지 않습니다.
type ControlJournal interface {
	Check(context.Context) error
	Load(context.Context) (*backupjob.ServiceControl, error)
	Save(context.Context, *backupjob.ServiceControl) error
}
type JenkinsController struct {
	target  GuestTarget
	runner  GuestRunner
	journal ControlJournal
	record  *backupjob.ServiceControl
	healthy bool
}
type inspectedContainer struct {
	ID     string
	Config struct{ StopSignal string }
	State  struct {
		Running, Restarting, OOMKilled bool
		ExitCode                       int
		Health                         *struct{ Status string }
	}
	Mounts []struct {
		Source, Destination string
		RW                  bool
	}
}

func NewJenkinsController(t GuestTarget, r GuestRunner, j ControlJournal) (*JenkinsController, error) {
	if t.Name == "" || t.OperationID == "" || t.Generation <= 0 || t.Container != "jenkins" || t.Mount != "/var/lib/jenkins" || t.UUID == "" || t.Filesystem != "ext4" || t.Device != "/dev/vdb" || r == nil || j == nil {
		return nil, fmt.Errorf("대상 식별자와 현재 권한의 DB 제어 이력이 필요합니다")
	}
	return &JenkinsController{target: t, runner: r, journal: j}, nil
}
func (c *JenkinsController) load(ctx context.Context, name string) error {
	if name != c.target.Name {
		return fmt.Errorf("다른 대상의 제어는 허용하지 않습니다")
	}
	if err := c.journal.Check(ctx); err != nil {
		return err
	}
	r, err := c.journal.Load(ctx)
	if err != nil {
		return err
	}
	if r != nil && (r.OperationID != c.target.OperationID || r.Target != name || r.Mount != c.target.Mount || r.UUID != c.target.UUID || r.Device != c.target.Device || r.ContainerID == "" || r.Generation > c.target.Generation) {
		return fmt.Errorf("저장된 제어 대상 또는 세대를 대조해야 합니다")
	}
	if r != nil && r.Phases == nil {
		r.Phases = map[string]backupjob.ServicePhase{}
	}
	if r != nil {
		commands := map[string][]string{"stop": {"docker", "stop", "--timeout=-1", r.ContainerID}, "sync": {"sync", "--file-system", c.target.Mount}, "freeze": {"fsfreeze", "--freeze", c.target.Mount}, "thaw": {"python3", "-c", thawScript, c.target.Mount}, "start": {"docker", "start", r.ContainerID}}
		for phase, p := range r.Phases {
			args, ok := commands[phase]
			unit, hash := phaseIdentity(c.target.OperationID, phase, args)
			if !ok || p.Unit != unit || p.CommandHash != hash || (p.Status != "requested" && p.Status != "complete" && p.Status != "failed") {
				return fmt.Errorf("저장된 게스트 요청 정보가 올바르지 않습니다")
			}
		}
		if _, ok := r.Phases["freeze"]; ok && (r.Phases["stop"].Status != "complete" || r.Phases["sync"].Status != "complete") {
			return fmt.Errorf("동결 전 종료·쓰기 반영 이력 대조가 필요합니다")
		}
	}
	c.record = r
	return nil
}
func (c *JenkinsController) save(ctx context.Context) error {
	c.record.Generation = c.target.Generation
	return c.journal.Save(ctx, c.record)
}
func (c *JenkinsController) inspect(ctx context.Context) (inspectedContainer, error) {
	var result inspectedContainer
	data, err := c.runner.Run(ctx, "findmnt", "--json", "--mountpoint", c.target.Mount, "--output", "SOURCE,FSTYPE,UUID,TARGET")
	if err != nil {
		return result, fmt.Errorf("데이터 마운트 조회 실패")
	}
	var mount struct {
		Filesystems []struct{ Source, Fstype, UUID, Target string }
	}
	if json.Unmarshal(data, &mount) != nil || len(mount.Filesystems) != 1 {
		return result, fmt.Errorf("정확한 마운트 확인이 필요합니다")
	}
	m := mount.Filesystems[0]
	if m.Source != c.target.Device || m.Fstype != c.target.Filesystem || m.UUID != c.target.UUID || m.Target != c.target.Mount {
		return result, fmt.Errorf("데이터 파일시스템 식별자 불일치")
	}
	id := c.target.Container
	if c.record != nil {
		id = c.record.ContainerID
	}
	data, err = c.runner.Run(ctx, "docker", "inspect", id)
	if err != nil {
		return result, fmt.Errorf("컨테이너 조회 실패")
	}
	var rows []inspectedContainer
	if json.Unmarshal(data, &rows) != nil || len(rows) != 1 || rows[0].ID == "" {
		return result, fmt.Errorf("컨테이너 응답 오류")
	}
	result = rows[0]
	if c.record != nil && result.ID != c.record.ContainerID {
		return result, fmt.Errorf("기존 컨테이너가 교체됐습니다")
	}
	bound := false
	for _, b := range result.Mounts {
		if b.Source == c.target.Mount && b.Destination == "/var/jenkins_home" && b.RW {
			bound = true
		}
	}
	if !bound {
		return result, fmt.Errorf("컨테이너 데이터 연결 불일치")
	}
	return result, nil
}
func (c *JenkinsController) PrepareControl(ctx context.Context, name string) error {
	if err := c.load(ctx, name); err != nil {
		return err
	}
	if c.record != nil {
		return nil
	}
	state, err := c.inspect(ctx)
	if err != nil {
		return err
	}
	if !state.State.Running || state.State.Restarting || state.State.Health == nil || state.State.Health.Status != "healthy" {
		return fmt.Errorf("정상 실행 중인 Jenkins 확인이 필요합니다")
	}
	signal := state.Config.StopSignal
	if signal != "" && signal != "SIGTERM" && signal != "TERM" && signal != "15" {
		return fmt.Errorf("종료 신호가 SIGTERM이 아닙니다")
	}
	c.record = &backupjob.ServiceControl{OperationID: c.target.OperationID, Target: name, ContainerID: state.ID, Mount: c.target.Mount, UUID: c.target.UUID, Device: c.target.Device, Phases: map[string]backupjob.ServicePhase{}}
	return c.save(ctx)
}

// phase는 요청 전에 DB에 단발 작업 이름을 기록합니다. 기존 요청은 재생성하지 않고 결과만 조회합니다.
func (c *JenkinsController) phase(ctx context.Context, name string, args ...string) error {
	p, exists := c.record.Phases[name]
	unit, hash := phaseIdentity(c.target.OperationID, name, args)
	if exists && (p.CommandHash != hash || p.Unit != unit) {
		return fmt.Errorf("기존 제어 명령과 다른 요청은 허용하지 않습니다")
	}
	if !exists {
		c.record.Phases[name] = backupjob.ServicePhase{Unit: unit, CommandHash: hash, Status: "requested"}
		if err := c.save(ctx); err != nil {
			return err
		}
		if err := c.journal.Check(ctx); err != nil {
			return err
		}
		command := []string{"systemd-run", "--no-block", "--unit=" + unit, "--property=Type=oneshot", "--property=RemainAfterExit=yes", "--property=TimeoutStartSec=infinity", "--"}
		if _, err := c.runner.Run(ctx, append(command, args...)...); err != nil {
			return fmt.Errorf("명령 접수 여부 확인 필요: 같은 명령을 다시 보내지 않습니다")
		}
	}
	return c.await(ctx, name, false)
}
func phaseIdentity(operation, phase string, args []string) (string, string) {
	encoded, _ := json.Marshal(args)
	digest := sha256.Sum256(encoded)
	id := sha256.Sum256([]byte(operation))
	return fmt.Sprintf("vbm-%x-%s.service", id[:12], phase), hex.EncodeToString(digest[:])
}
func (c *JenkinsController) await(ctx context.Context, name string, allowFailure bool) error {
	for {
		if err := c.journal.Check(ctx); err != nil {
			return err
		}
		p := c.record.Phases[name]
		if p.Status == "complete" {
			return nil
		}
		if p.Status == "failed" {
			if allowFailure {
				return nil
			}
			return fmt.Errorf("게스트 제어 명령 실패: 재개 대조가 필요합니다")
		}
		if p.Status != "requested" {
			return fmt.Errorf("제어 이력 상태 오류")
		}
		data, err := c.runner.Run(ctx, "systemctl", "show", p.Unit, "--property=LoadState", "--property=ActiveState", "--property=SubState", "--property=Result", "--property=ExecMainStatus")
		if err != nil {
			return fmt.Errorf("기존 게스트 명령의 완료 여부를 확인하지 못했습니다")
		}
		values := map[string]string{}
		for _, line := range strings.Split(string(data), "\n") {
			v := strings.SplitN(line, "=", 2)
			if len(v) == 2 {
				values[v[0]] = v[1]
			}
		}
		if values["LoadState"] != "loaded" {
			return fmt.Errorf("명령 접수 여부 미확정: 다음 제어를 차단합니다")
		}
		if values["ActiveState"] == "active" && values["SubState"] == "exited" && values["Result"] == "success" && values["ExecMainStatus"] == "0" {
			p.Status = "complete"
			c.record.Phases[name] = p
			return c.save(ctx)
		}
		if values["ActiveState"] == "failed" {
			p.Status = "failed"
			c.record.Phases[name] = p
			if err := c.save(ctx); err != nil {
				return err
			}
			if allowFailure {
				return nil
			}
			return fmt.Errorf("게스트 제어 명령 실패")
		}
		if values["ActiveState"] != "activating" {
			return fmt.Errorf("기존 게스트 명령 상태를 대조해야 합니다")
		}
		timer := time.NewTimer(200 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			return fmt.Errorf("기존 명령 진행 중: 재개 대조 대기")
		case <-timer.C:
		}
	}
}
func (c *JenkinsController) Stop(ctx context.Context, name string) error {
	if err := c.load(ctx, name); err != nil {
		return err
	}
	if c.record == nil {
		return fmt.Errorf("제어 준비 기록이 필요합니다")
	}
	if _, err := c.inspect(ctx); err != nil {
		return err
	}
	if err := c.phase(ctx, "stop", "docker", "stop", "--timeout=-1", c.record.ContainerID); err != nil {
		return err
	}
	state, err := c.inspect(ctx)
	if err != nil {
		return err
	}
	if state.State.Running || state.State.Restarting || state.State.OOMKilled || (state.State.ExitCode != 0 && state.State.ExitCode != 143) {
		return fmt.Errorf("정상 종료를 확인하지 못했습니다")
	}
	return nil
}
func (c *JenkinsController) Flush(ctx context.Context, name string) error {
	if err := c.load(ctx, name); err != nil {
		return err
	}
	if c.record == nil || c.record.Phases["stop"].Status != "complete" {
		return fmt.Errorf("완료된 종료 이력이 필요합니다")
	}
	state, err := c.inspect(ctx)
	if err != nil {
		return err
	}
	if state.State.Running || state.State.Restarting || state.State.OOMKilled || (state.State.ExitCode != 0 && state.State.ExitCode != 143) {
		return fmt.Errorf("정상 종료 상태가 아닙니다")
	}
	if err := c.phase(ctx, "sync", "sync", "--file-system", c.target.Mount); err != nil {
		return err
	}
	return c.phase(ctx, "freeze", "fsfreeze", "--freeze", c.target.Mount)
}

const thawScript = `import errno,fcntl,os,sys
fd=os.open(sys.argv[1],os.O_RDONLY|os.O_DIRECTORY)
try:
 try: fcntl.ioctl(fd,0xC0045878,0)
 except OSError as error:
  if error.errno!=errno.EINVAL: raise
finally: os.close(fd)
`

func (c *JenkinsController) Resume(ctx context.Context, name string) error {
	if err := c.load(ctx, name); err != nil {
		return err
	}
	c.healthy = false
	if c.record == nil {
		return c.PrepareControl(ctx, name)
	}
	if _, err := c.inspect(ctx); err != nil {
		return err
	}
	if _, ok := c.record.Phases["stop"]; ok {
		if err := c.await(ctx, "stop", false); err != nil {
			return err
		}
	}
	if _, ok := c.record.Phases["freeze"]; ok {
		if err := c.await(ctx, "freeze", true); err != nil {
			return err
		}
		if err := c.phase(ctx, "thaw", "python3", "-c", thawScript, c.target.Mount); err != nil {
			return err
		}
	}
	state, err := c.inspect(ctx)
	if err != nil {
		return err
	}
	if !state.State.Running {
		if c.record.Phases["stop"].Status != "complete" {
			return fmt.Errorf("중지 원인을 확인하기 전 임의 재시작하지 않습니다")
		}
		if err := c.phase(ctx, "start", "docker", "start", c.record.ContainerID); err != nil {
			return err
		}
	} else if _, ok := c.record.Phases["start"]; ok {
		if err := c.await(ctx, "start", false); err != nil {
			return err
		}
	}
	return nil
}
func (c *JenkinsController) Healthy(ctx context.Context, name string) error {
	if err := c.load(ctx, name); err != nil {
		return err
	}
	c.healthy = false
	if c.record != nil {
		for _, phase := range []string{"stop", "start"} {
			if p, ok := c.record.Phases[phase]; ok && p.Status != "complete" {
				return fmt.Errorf("기존 종료·재개 명령이 미해결입니다")
			}
		}
		if _, ok := c.record.Phases["freeze"]; ok && c.record.Phases["thaw"].Status != "complete" {
			return fmt.Errorf("기존 동결 요청의 해제 완료 확인이 필요합니다")
		}
	}
	state, err := c.inspect(ctx)
	if err != nil {
		return err
	}
	if !state.State.Running || state.State.Restarting || state.State.Health == nil || state.State.Health.Status != "healthy" {
		return fmt.Errorf("Jenkins 정상 상태 확인 대기")
	}
	c.healthy = true
	return c.journal.Check(ctx)
}
func (c *JenkinsController) CompleteControl(ctx context.Context, name string) error {
	if !c.healthy {
		return fmt.Errorf("정상 재개 확인이 필요합니다")
	}
	return c.Healthy(ctx, name)
}
