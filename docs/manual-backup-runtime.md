# 운영 수동 백업

현재 연결 범위는 세 컨트롤러의 Active 관리기와 기존 Jenkins Cinder 볼륨이다. 사용자 명령은 수동 전체 백업 요청, 작업 상태, 백업 목록이다. 웹이나 별도 시험 도구를 추가하지 않는다.

## 배포 및 실행

Windows에서 backup-manager.runtime, backupctl.runtime, prepare_backup_runtime.py, backup-runtime-deploy.yml, backup-runtime.SHA256SUMS를 controller-1의 ~/volume-backup-manager-check에 전송한다.

```bash
cd ~/volume-backup-manager-check
sha256sum -c backup-runtime.SHA256SUMS &&
chmod 700 ./backupctl.runtime &&
python prepare_backup_runtime.py &&
ansible-playbook -i ~/kolla-deploy/multinode ./backup-runtime-deploy.yml --syntax-check &&
ansible-playbook -i ~/kolla-deploy/multinode ./backup-runtime-deploy.yml -k -K -e '{"ansible_become":true}'
```

준비 스크립트는 기존 cinder-read-check의 접속·자격정보를 재사용하고 세 노드에 배포할 파일을 만든다. 개인키나 인증 값을 출력하지 않는다. backup-runtime-staging에는 비밀 정보가 있으므로 내용을 공유하지 않는다. 기존 Jenkins 대상은 버전 2 이상으로 준비하고 preparation=jenkins-stop-freeze를 지정한다. globals.yml, DB 스키마, OpenStack 서비스 설정은 바꾸지 않는다.

배포 playbook은 관리기를 한 대씩 중지하고 새 실행 파일과 설정을 적용한다. 이전 실행 파일·설정의 백업을 남기고 재시작 실패 시 해당 노드에서 복원을 시도한 뒤 배포를 중단한다. 기존 systemd unit을 유지하며 예약 실행은 꺼둔다. 배포 자체는 백업 요청을 만들지 않는다.

실제 실행은 다음 명령이다. Jenkins가 일시 중단된다.

```bash
./backupctl.runtime run \
  --settings ~/volume-backup-manager-coordinator/mariadb.json \
  --connection ~/volume-backup-manager-coordinator/cinder-connection.json jenkins

./backupctl.runtime status --settings ~/volume-backup-manager-coordinator/mariadb.json jenkins
./backupctl.runtime list --settings ~/volume-backup-manager-coordinator/mariadb.json jenkins
```

## 처리 흐름

CLI는 전용 DB에 수동 요청만 등록한다. Active 권한이 없어도 요청 등록은 가능하지만 실행은 불가능하다. 기존 active_target 고유 제약으로 대상별 진행·미해결 작업을 하나로 제한한다. Active는 대기 요청을 CAS로 인계하고 현재 설정 버전과 고정 볼륨을 확인한다.

Jenkins 정상 종료 → sync → fsfreeze → Cinder 스냅샷 생성·available 확인 → 동결 해제 → Jenkins 시작·healthy 확인 → 스냅샷 기반 Cinder 전체 백업 → available 및 원본/시점 메타데이터 확인 → 백업 이력 저장·작업 완료 → 소유권이 일치하는 임시 스냅샷만 삭제 순서다. Swift 업로드는 기존 Cinder backup 서비스의 백엔드 설정을 따른다.

외부 생성 요청은 의도를 DB에 먼저 기록한다. 새 Active는 기존 ID와 서비스 제어 기록을 대조하며 생성 요청을 반복하지 않는다. 스냅샷 ID 없이 접수가 불명확한 경우에는 서비스 재개를 우선하고 자동 진행을 보류한다. 미해결 요청은 다음 수동 백업도 차단한다.

초기 단계 제한시간은 종료·동결·스냅샷 준비 구간 180초, healthy 확인 300초, 백업 생성 7200초다. settings.json의 backup 설정으로 바꿀 수 있다. 제한시간이 지나도 서버 작업을 종료로 추정하거나 새 백업을 만들지 않는다. 권한이나 접속을 상실한 동안 VM 재개를 보장하는 별도 타이머는 없다.

작업 완료는 Cinder 메타데이터 검증 완료를 의미한다. 새 볼륨 복원 검증과는 구분하며 RestoreVerified를 설정하지 않는다. 임시 스냅샷 삭제는 backup list의 임시_스냅샷_정리 값 pending/requested/done으로 별도 기록한다. 삭제 오류는 성공한 백업을 실패로 바꾸지 않는다. 기존 백업본을 삭제하는 보존 정리는 아직 연결하지 않는다.

예약·MySQL 실행·보존 삭제·Slack·복원 실행은 이번 연결 범위 밖이다. MySQL 기본 정책과 대상 설정 구조는 유지하고 실제 볼륨이 정해질 때 연결한다. 실제 스냅샷·백업·복원 성공은 서버 실행 결과로 확인해야 한다.

스냅샷을 백업 원본으로 지정하는 snapshot_id와 백업 data_timestamp의 의미는 [Cinder 공식 API 문서](https://docs.openstack.org/api-ref/block-storage/v3/)를 기준으로 한다.
