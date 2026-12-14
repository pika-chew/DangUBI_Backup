package backupjob

// ServiceControl은 관리기 DB에 보관하는 작업별 제어 이력입니다. VM 자동 복구 장치가 아닙니다.
type ServiceControl struct {
	OperationID, Target, ContainerID, Mount, UUID, Device string
	Generation                                            int64
	Phases                                                map[string]ServicePhase
}
type ServicePhase struct{ Unit, CommandHash, Status string }
