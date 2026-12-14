# Cinder 생성 요청과 상태 추적

`internal/cinder/write.go`의 NewWriter는 읽기 전용 CLI와 분리된 생성 클라이언트다. 아직 관리기 실행 루프·실제 자격정보·서비스 중지 기능에는 연결하지 않았다.

- CreateSnapshot: 원본 volume_id, 작업 식별 이름, force=true로 스냅샷 생성을 한 번 요청한다.
- CreateBackup: volume_id와 필수 snapshot_id, 작업 식별 이름, 전체/증분 여부, force=true로 백업 생성을 한 번 요청한다. 스냅샷 없이 원본 볼륨을 직접 백업하는 호출은 허용하지 않는다.
- 생성 API의 202 응답에서 유효한 ID를 받은 경우에만 ID를 반환한다. 이 ID는 호출자가 저장소에 먼저 기록한 뒤 조회해야 한다. 저장 실패 시 새 생성 요청을 보내지 않고 확인 필요로 남겨야 한다.
- 통신 단절·408·5xx·예상 밖 응답·202의 잘못된 본문은 CreateError.Uncertain=true로 반환한다. 401을 포함한 어떤 생성 요청도 자동 재전송하지 않는다. 4xx 거절도 자동 재시도하지 않는다.
- SnapshotStatus와 BackupStatus는 기존 ID의 현재 상태를 조회한다. WaitAvailable은 creating/backing-up만 대기하고 available이면 반환한다. error 또는 그 외 상태·조회 오류는 호출자에게 돌려준다. 404와 시간 초과를 작업 종료나 미접수로 판단하지 않는다.
- WaitAvailable에는 반드시 작업 제한시간이 있는 context를 전달해야 한다. 현재 구현은 조회 오류의 자체 반복 대신 상위 관리기가 제한 재시도 여부를 결정하게 한다.

force는 연결된 볼륨에 대한 API 요청 허용 옵션이다. 애플리케이션 정상 종료·쓰기 반영·파일시스템 제어를 대신하지 않는다. 호출자는 etcd 실행 권한 확인, DB 재개 필요·제어 이력 기록, 서비스 정리 후에 생성해야 한다. VM 독립 보호장치는 사용자 결정으로 제외했다. 권한 상실로 요청이 취소되더라도 서버에서 계속 처리될 수 있으므로 후임 관리기가 기존 요청을 대조해야 한다. 이 클라이언트만으로 외부 API의 중복 실행이 차단되는 것은 아니다.

증분의 부모는 Cinder가 결정한다. 프로그램이 부모 ID를 지정하거나 체인을 병합하지 않는다. 생성 전 원본/스냅샷 소속 확인과 생성 후 원본 ID·방식 검증은 다음 실행 조율 단계에서 연결한다. available은 Cinder 완료 상태이며 복구 검증 성공을 의미하지 않는다.

시험은 메모리 HTTP 전송으로 전체·증분 본문, 생성 1회 제한, 응답 단절, 잘못된 응답, 입력 검증, 상태 대기와 취소를 확인했다. 실제 Cinder·Swift·etcd·Galera 접속이나 스냅샷/백업 생성은 수행하지 않았다.

근거: [OpenStack Cinder v3 공식 API](https://docs.openstack.org/api-ref/block-storage/v3/#create-a-backup), [스냅샷 생성 API](https://docs.openstack.org/api-ref/block-storage/v3/#create-a-snapshot). 실제 배포 환경에서의 스냅샷 기반 증분 지원·동작은 별도 검증이 필요하다.
