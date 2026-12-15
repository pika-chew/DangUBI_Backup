# 관리기 상주 권한 모드

backup-manager --coordinate --settings <파일>은 권한·저장소 준비 상태를 유지하는 실제 접속 모드다. --simulate와 분리한다. 아직 자동 백업 실행기가 아니며 Cinder·Swift·서비스 제어·예약·정리·Slack을 호출하지 않는다.

설정은 node_id, endpoints(3개), ca_file, certificate_file, key_file, database_settings, lease_ttl_seconds, request_timeout_seconds, validation_interval_seconds를 받는다. 파일 경로는 설정 파일 기준이다. 노드별 신뢰한 클라이언트 인증서와 로컬 DB의 승인 지문 TLS 설정을 별도로 준비해야 한다. deploy/prepare_coordinator_nodes.py가 controller-1에서 노드별 파일을 새로 준비한다. 기존 일회 시험용 클라이언트 인증서를 세 운영 노드에 공유하지 않는다.

시작 시 DB 접속을 확인한 뒤 etcd 선출을 기다린다. 권한을 받으면 SQLStore.WithAuthority로 DB 세대를 등록하고 미해결 작업 목록을 수집한다. 실제 자원 대조 없이 작업을 자동 진행하지 않는다. 준비가 끝나면 노드·Active 상태·권한 세대·백업 실행 false를 JSON으로 출력한다. 대기 상태와 정상 종료도 내부 출력만 남기며 Slack 알림은 없다.

Active는 지정한 간격으로 etcd 권한과 DB 미해결 목록 조회를 확인한다. 권한 상실·DB 검사 실패는 진행을 중단하고 프로세스를 종료한다. 종료 시 별도 제한시간으로 권한 반납을 시도한다. 반납 확인이 실패하면 오류를 반환하며 강제 삭제하거나 새 권한으로 위장하지 않는다. 다른 후보의 실제 인계 시간은 lease·통신 상태와 실행 관리 방식에 달려 있으므로 아직 확정하지 않는다.

대기 프로세스의 권한 획득 대기는 취소할 수 있고, Active 프로세스는 SIGINT/SIGTERM으로 정상 종료할 수 있다. 자체 무한 재시작은 없다. 자동 재시작과 systemd 서비스 등록은 수동 3프로세스 인계 검증 이후에 결정한다.

주의: DB 미해결 목록 읽기가 성공해도 모든 운영 DB 상태·복제·공간·권한을 지속 검증한 것은 아니다. 이 모드가 Active라고 해서 자동 백업 운영 준비가 끝났다는 뜻은 아니다. 기본 사용자 상태/백업 CLI의 기능도 바꾸지 않는다.

모의 시험은 정상 취소/반납, DB 활성화 실패 시 Active 미표시, 권한 상실 종료, 주기 DB 검사 실패 시 반납을 확인했다. Linux 교차 빌드는 서버에서 실행·장애 전환을 검증한 결과가 아니다.

## 수동 3프로세스 시험 준비

실제 SSH 계정은 controller-1=operator-1, controller-2=operator-2, controller-3=operator-3이며 홈도 각각 /home/operator-1·operator-2·operator-3으로 확인됐다. ansible_user를 공통 값으로 강제하지 않고 inventory를 따른다. 연결 변수의 권한 상승을 막기 위해 -e '{"ansible_become":false}'만 명시한다. 실행 계정 검사는 노드별 확인값과 대조하며 완화하지 않는다. changed=0으로 검사에서 중단된 경우 파일 복사·기동 전이므로 삭제나 인증서 재발급을 하지 않는다.

prepare_coordinator_nodes.py는 ~/volume-backup-manager-check/coordinator-staging에 각 노드용 실행 파일·서로 다른 clientAuth 인증서/개인키·공개 CA·같은 전용 DB 비밀 파일·로컬 DB 지문 설정·상주 설정을 만든다. 원본 CA 개인키는 서명에만 사용하며 이 디렉터리에 복사하지 않는다. 노드별 폴더는 0700이고 파일은 0600(실행 파일700)이다. 기존 폴더가 있으면 중단한다.

coordinator-trial.yml은 신뢰한 inventory SSH 접속으로 각 노드의 확인된 사용자 홈 아래 volume-backup-manager-coordinator에 해당 노드 파일만 복사한다. 노드별 계정과 새 디렉터리를 요구하고 기존 경로는 덮어쓰지 않는다. 파일 복사 결과는 no_log로 감추며 비밀 내용은 출력하지 않는다. systemd·자동 시작·sudo 권한·기존 서비스 설정은 등록/변경하지 않는다. 사용자 재시도에는 coordinator-trial-v2.yml 이름으로 수정본을 제공해 서버의 원본 파일을 보존한다.

복사 후 nohup으로 수동 백그라운드 실행하고 PID와 상태 로그를 사용자 디렉터리에 기록한다. 정상 예상은 1대 Active·2대 대기이며 모두 백업_실행=false다. 시험 값은 lease15초·요청3초·상태검사3초, DB요청5초다. 실제 운영 SLA나 인계 시간 보장값으로 확정한 것은 아니다. 초기 기동 로그만으로 장기 가용성을 검증했다고 보지 않는다.

중간 실패 시 일부 노드 프로세스가 이미 실행됐을 수 있다. playbook을 반복하거나 폴더를 삭제하지 않고 PID·로그·실행 경로를 먼저 대조한다. Active 노드 종료·인계 시험은 최초 3프로세스 상태를 확인한 뒤 별도로 수행한다. 중지는 PID 재사용 여부와 실행 경로를 확인하여 SIGTERM을 보내야 하며 광범위 프로세스 종료를 사용하지 않는다.

## systemd 준비 단계

수동 시험에서 ctl3 정상 종료→ctl2 세대5 인계, ctl3 대기 재합류, ctl2 강제 종료→ctl1 세대6 인계, ctl2 대기 재합류가 관측됐다. 정확한 인계 지연·호스트 장애·통신 분할을 검증한 것은 아니다.

prepare-coordinator-systemd.yml은 노드별 사용자·기존 보호 파일을 확인하고 새 /etc/systemd/system/volume-backup-manager.service만 설치한다. 기존 unit이 있으면 덮어쓰지 않는다. 대상 systemd의 systemd-analyze verify로 검사하고 daemon-reload만 한다. 준비 단계에서는 enable/start/stop을 호출하지 않는다. 따라서 현재 수동 프로세스는 유지되고 새 unit은 loaded/inactive/disabled가 예상된다.

unit은 기존 노드별 운영 계정으로 동일한 --coordinate 모드를 실행한다. 비정상 종료 시5초 후 재시작하며 시작 횟수 제한은 사용하지 않는다. 영구 설정 오류는 주기적으로 실패 로그를 남기므로 관리자 수정이 필요하다. systemctl stop은 자동 재시작 대상이 아니다. 정상 종료 제한은20초, 로그는 journal이다. 홈/시스템 파일의 읽기 전용 보호와 권한 상승 금지를 적용하며 이 모드는 로컬 파일을 쓰지 않는다. 운영 시간값은 현재 시험 단계의 선택이며 장기 정책 검토는 별개다.

준비 파일의 Windows 로컬 점검은 텍스트·대상·체크섬 범위다. 실제 YAML/systemd 문법은 사용자 서버에서 syntax-check와 systemd-analyze verify로 확인한다. 준비 단계 성공 뒤 수동 PID를 실행경로와 함께 확인하여 한 노드씩 종료하고 systemd를 start/enable하는 별도 전환 절차가 필요하다. 수동 실행과 systemd를 동시에 시작하지 않는다. 아직 자동 백업 기능을 활성화하지 않는다.

coordinator-systemd-migrate.yml은 --limit으로 한 노드만 지정해야 한다. 준비된 unit의 inactive 상태와 노드별 User를 확인한 뒤 수동 PID의 실행 파일·작업 경로·소유자·--coordinate 인자를 검사한다. pidfd로 SIGTERM을 보내고 최대20초 종료를 확인한 후에만 새 systemd 서비스를 시작한다. 5초 후 active를 확인하고 부팅 시작을 enable한다. systemd active는 프로세스 실행 상태이며 관리기의 Active 권한과 다르다. 권한 상태는 journal의 JSON으로 판정한다.

최초 전환 대상은 대기 중인 controller-2다. 다른 노드는 변경하지 않는다. 시작 실패 시 해당 replacement 서비스만 stop/disable하고 journal을 출력한다. 자동으로 수동 프로세스를 다시 만들거나 다른 노드를 종료하지 않는다. 중간 실패 뒤 반복 실행하지 않는다. 전환 후에는 오래된 coordinator.pid를 현재 프로세스 판단에 사용하지 않고 systemctl MainPID와 journal을 사용한다. 수동 실행 로그는 과거 기록으로 보존한다.
