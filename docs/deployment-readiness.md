# 실제 환경 배치 우선순위

2026-11-15. Slack 알림은 배치의 선행 조건이 아니다. 사용자의 지시에 따라 알림 구현보다 실제 Linux 환경 배치·접속 검증을 우선한다.

## 현재 배치 가능한 범위

Linux amd64 실행 파일 두 개를 준비한다. 서버에 Go 설치는 필요하지 않다.

- backup-manager --simulate: 메모리 모의실행만 지원한다. 운영 데몬 실행 옵션과 자동 예약 루프는 아직 없다.
- backupctl defaults: 접속 없이 기본 정책을 출력한다.
- backupctl status/list --connection: 실제 외부 설정을 공급하면 Keystone 인증과 Cinder 읽기 전용 조회가 가능하다. 서버 검증은 아직 하지 않았다.
- backupctl db-check/status/list --settings: 관리기 전용 DB 접속과 저장 이력 조회가 가능하다. 전용 DB·계정·스키마가 실제 준비됐는지는 확인이 필요하다. 이 명령이 생성해 주지는 않는다.

실행 파일을 복사하는 것과 자동 백업 운영 적용은 구분한다. 지금은 systemd 자동 시작 서비스나 컨테이너를 등록하지 않는다. 기존 Kolla·Galera·Cinder 설정을 변경하지 않는다.

## 단계

1. controller-1의 CPU 종류, 현재 etcd 배치, Cinder 백업 서비스 상태를 읽기 전용으로 확인한다.
2. CPU 종류가 x86_64이면 제공한 Linux amd64 파일을 사용자 홈의 별도 디렉터리에서 실행하여 defaults와 --simulate를 확인한다. 시스템 경로·서비스 등록 불필요.
3. 실제 접속 설정은 서버에서 별도 준비하고 Cinder status/list를 확인한다. 비밀번호·토큰을 채팅이나 저장소에 넣지 않는다.
4. etcd 현재 상태와 전용 MariaDB DB·계정·스키마 준비 상태를 확인하고 필요한 적용 범위를 결정한다. OpenStack 기존 DB·계정·테이블을 재사용하거나 변경하지 않는다.
5. 운영 실행 루프, 실제 서비스 제어부, 독립 재개 장치를 연결한 뒤 별도 시험 볼륨으로 생성·새 볼륨 복원을 검증한다. Jenkins 원본에 중지·복원 시험을 시작하지 않는다.
6. 운영 적용 조건이 확인되면 세 컨트롤러의 실행 방식과 장애 인계를 적용한다. Slack은 이 흐름을 막는 선행 작업으로 두지 않는다.

## 로컬 배포 묶음

dist/volume-backup-manager-linux-amd64.tar.gz 안에는 backupctl, backup-manager, SHA256SUMS, 이 안내 문서가 있다. 실제 접속 주소·자격정보·자동 설치기는 포함하지 않는다.

대상 서버가 x86_64임을 확인한 후에만 사용한다. 사용자가 기존 controller-1 터미널에서 파일을 받은 별도 디렉터리에서 다음을 실행할 수 있다.

```sh
sha256sum -c SHA256SUMS
chmod 700 ./backupctl ./backup-manager
./backupctl defaults
./backup-manager --simulate
```

이번 로컬 세션에서는 SSH 접속을 시도했으나 확인된 controller-1 호스트 키가 없어 엄격 검증에서 중단됐다. 호스트 키 검증을 우회하거나 서버 파일을 복사하지 않았다. 따라서 서버에 배치·실행됐다고 판단할 수 없다. 사용자 터미널의 실행 결과 또는 신뢰할 수 있는 접속 경로가 필요하다.
