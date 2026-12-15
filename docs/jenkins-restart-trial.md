# Jenkins 정상 종료·인계·재개 시험

실제 Jenkins 서비스 중단을 수반하는 수동 시험이다. 기존 operator-1 개인키와 전용 known_hosts, storage-validation의 DB/etcd 설정을 재사용한다. VM 독립 복구 감시기나 타이머를 추가하지 않는다.

## 실행 흐름

1. 기존 coordinator 서비스 3개를 잠시 중지한다. etcd/MariaDB 및 다른 OpenStack 서비스는 유지한다.
2. controller-1의 시험 인스턴스 A가 권한을 얻고 미해결 작업이 없는지 확인한다. 고유 restart-validation 대상과 restart-check 작업을 전용 DB에 등록한다. 실제 Jenkins/mysql 대상 설정은 바꾸지 않는다.
3. 실행 중인 Jenkins 컨테이너 ID, 정상 상태, 데이터 볼륨 UUID와 bind를 대조한다. ServiceStopRequested와 stop 단계 requested를 DB에 저장한 다음 SIGTERM 기반 docker stop --timeout=-1을 단발 명령으로 실행한다. 강제 종료로 전환하지 않는다.
4. 정상 종료 및 완료 이력을 확인한 A가 권한을 반납한다. 시험 인스턴스 B가 새 권한을 얻고 DB의 기존 작업을 인계한다. 이전 권한 차단을 확인한다.
5. B가 저장된 동일 컨테이너를 시작하고 healthy를 최대 5분간 확인한다. 정상 재개와 단계 완료를 확인한 뒤 시험 stop/start 단발 서비스를 정리한다.
6. 시험 작업은 백업 성공과 구분하여 실패 종료로 보관한다. 세 DB에서 stop/start 완료, 새 세대, ResumeRequired=false를 확인한다. 정상 경로의 종료·시작 생성 요청은 각각 1회다.
7. 성공·실패 뒤 Ansible always 단계에서 기존 관리기 서비스 3개를 다시 시작한다. 운영 바이너리나 설정은 교체하지 않는다.

같은 controller-1에서 서로 다른 시험 관리기 인스턴스를 사용한다. 실제 컨트롤러 강제 종료·통신 분할 시험과 구분한다. 파일시스템 동결·쓰기 반영 명령이나 Cinder/Swift API를 호출하지 않는다.

## 제한시간과 오류 처리

종료 완료 확인은 2분, 정상 재개 확인은 5분, 오류 후 현재 시험 관리기의 재개 확인은 최대 3분이다. 전체 시험 연결의 제한시간은 15분이다. 이 수치는 시험 도구의 한도이며 향후 백업 정책의 확정값이 아니다. Jenkins 시작 시간이나 중단 시간을 보장하지 않는다.

종료 확인 제한시간을 넘겨도 docker stop을 SIGKILL로 바꾸거나 취소하지 않는다. 현재 권한이 유지되는 시험 관리기가 DB와 기존 단발 명령을 대조하여 재개를 시도한다. 응답 단절 후 동일 명령을 재전송하지 않는다.

VM 접속이나 DB/etcd 권한이 없으면 재개를 보장할 수 없다. 이 경우 정상 재개로 기록하지 않고 작업을 미해결로 남긴다. 오류 출력에는 작업 ID, 명령 요청 수와 오류시 재개 결과가 포함된다. 출력 확인 전에 시험을 다시 실행하지 않는다. 기존 coordinator를 재시작하는 것 자체는 Jenkins 재개를 의미하지 않는다.

## 실행

Windows에서 backup-jenkins-restart-check, jenkins-restart-trial.yml, jenkins-restart-trial.SHA256SUMS를 controller-1의 volume-backup-manager-check에 전송한다. 원격 SHA256 검사와 Ansible 구문 확인 후 -k -K 및 ansible_become=true로 playbook을 실행한다.

Show the restart trial result의 전체 JSON과 PLAY RECAP을 함께 확인한다. Jenkins_정상_재개=true, 종료_요청수=1, 시작_요청수=1, 이전_권한_차단=true, 동일_완료기록_DB수=3 및 세 노드 failed=0이 정상 기준이다.
