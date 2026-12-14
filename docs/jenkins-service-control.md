# 관리기 인계 기반 Jenkins 제어

2026-11-16 사용자 결정에 따라 VM 내부 자동 복구 감시기·타이머와 RecoveryGuard 필수 조건을 제거했다. 제어 이력은 Galera의 작업 JSON에 저장하고, etcd 권한을 인계받은 관리기가 실제 게스트 명령 결과를 대조하여 재개한다. 기존 SQL 스키마 변경은 필요하지 않다.

대상은 VM0b80f0ee-4ade-4438-bf64-a6b073d02dff의 컨테이너jenkins, /dev/vdb ext4 UUIDdf100d80-7a3e-4141-a738-dd05be347cf8, /var/lib/jenkins→/var/jenkins_home이다. Cinder 볼륨 ID는 728fa881-579f-4f21-9109-70d2b5d0d926이며 파일시스템 UUID와 다르다.

## 동작

1. ProcessService가 DB에 재개 필요와 중지 요청 의도를 먼저 저장한다.
2. PrepareControl은 장치·UUID·마운트·컨테이너 연결·정상 상태·SIGTERM을 확인하고 실제 컨테이너 ID를 작업에 고정한다.
3. 각 변경 요청 전에 작업 ID·현재 권한 세대·명령 지문·단발 실행 이름을 DB에 저장한다. ServiceJournal은 현재 etcd 권한과 SQL 세대 검사를 사용한다.
4. docker stop --timeout=-1로 강제 종료 없이 정상 종료를 요청한다. 확인 후 sync, fsfreeze를 각각 실행한다. 각 요청은 별도의 systemd 단발 서비스로 실행하고 완료 상태를 기록한다.
5. 새 Active는 같은 작업 이력과 단발 서비스 결과를 조회한다. 기존 요청을 다시 만들지 않는다. 늦은 종료·동결이 아직 진행 중이면 재시작을 차단한다.
6. 기존 동결 명령이 종료됐으면 동결 해제 후 컨테이너를 시작하고 running/healthy를 확인한다. ProcessService가 그 후에만 재개 필요를 해제한다. 인계 대조 전 재개한 작업은 확인필요로 남으며 새 백업을 자동 허용하지 않는다.

## VM에서 하는 일의 범위

systemd-run의 oneshot·RemainAfterExit는 SSH가 끊겨도 요청 결과를 새 Active가 확인하기 위한 단발 명령 기록이다. 자동 복구 정책이 아니다. 타이머·기한 감시기·독립 재개 프로그램·자동 재시작 정책을 설치하지 않는다. 관리기가 요청하지 않으면 VM이 스스로 동결 해제·재개하지 않는다.

완료된 단발 서비스는 메타데이터를 유지한다. 완료 작업의 이력 정리는 아직 연결하지 않았으며 자동 삭제하지 않는다. 관리기에서 unit 상태를 읽지 못하거나 unit이 없으면 미접수/완료로 단정하지 않는다. 전체 관리기에서 VM 접근 불가 시 복구필요와 새 백업 차단을 유지한다. 게스트 재부팅 등으로 단발 실행 기록이 사라진 경우 별도 대조가 필요하다.

동결 해제는 Linux FITHAW를 사용하며, 확인된 ext4가 이미 해제된 경우의 EINVAL만 허용한다. 다른 오류는 성공으로 처리하지 않는다. [Linux 공식 UAPI 정의](https://github.com/torvalds/linux/blob/master/include/uapi/linux/fs.h)를 기준으로 Linux 대상 구현을 사용한다.

제어 이력은 컨테이너·마운트 식별자를 바꾸거나 완료 요청을 초기화하지 못하도록 검사한다. 이전 Active는 DB 권한 검사를 통과하지 못한다. 다만 외부 요청과 권한 검사 사이의 간격을 완전히 제거하거나 이미 접수된 명령을 취소하는 것은 아니다. 그래서 미확정 요청은 재시도 대신 대조 대기로 처리한다.

## 검증과 미적용 범위

모의 게스트와 공유 이력으로 정상 중지·동결 후 새 Active의 해제·재개, 응답 단절 후 기존 요청 대조, 미완료 종료/동결의 재개 차단, unit 미발견, 잘못된 UUID와 저장 실패 차단, 이전 권한 거부를 확인했다. DB 저널 갱신이 상위 상태 저장 revision과 충돌하거나 덮어써지지 않는지도 시험했다.

현재 운영 --coordinate 모드에는 아직 제어 실행을 연결하지 않았다. 실제 Jenkins 중지·동결·단발 서비스 등록·새 바이너리 배포는 수행하지 않았다. os-ctl1 외의 관리기 사용자에서 게스트로 비대화식 SSH가 가능한지도 후속 확인 사항이다.

## 운영 계정의 읽기 전용 점검

backup-guest-inspect는 작업·DB·권한 변경 없이 findmnt와 docker inspect만 실행하는 별도 검증 도구다. 고정된 Jenkins UUID/장치/마운트/bind를 대조하고 컨테이너 ID·running·health의 선택 필드만 출력한다. 동결 해제 여부를 판정하거나 실제 재개 성공을 확인하는 도구는 아니다.

guest-read-check.yml은 inventory의 pika1/2/3으로 별도 실행 파일만 사용자 디렉터리에 배치하고 실행한다. 현재 backup-manager·systemd unit·설정은 교체하지 않는다. SSHRunner는 SSH_AUTH_SOCK/SSH_AGENT_PID를 제거하여 systemd 무인 실행과 같이 전달된 agent에 의존하지 않는다. 실패 시 같은 조건의 SSH sudo -n true만 추가 조회해 호스트키/키 인증/sudo 원인을 구분한다. known_hosts·키·계정·게스트 데이터·실행 상태는 변경하지 않는다.

이 단계의 모의 시험은 두 조회 명령 외에 변경 명령이 없는지와 다른 UUID가 정상으로 출력되지 않는지를 확인했다. 실제 세 노드 점검 성공은 사용자 실행 결과로 확인해야 한다.
