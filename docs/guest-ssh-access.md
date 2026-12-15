# Jenkins 게스트 접속 준비

현재 사용자 결정은 기존 operator-1 키를 공유하는 방식이다. 아래 신규 키 생성 절차 대신 `guest-ssh-existing-key.yml`을 controller-1의 operator-1 계정에서 실행한다. `/home/operator-1/.ssh/id_ed25519`에서 추출한 공개키가 OpenStack operator-1 키페어와 일치하고 실제 게스트 접속도 성공할 때만 각 coordinator/ssh/id_ed25519로 복사한다. 기존 일반 사용자 키는 보존하고 다른 목적지 키는 덮어쓰지 않는다. VM 공개키 등록은 변경하지 않는다. 개인키는 기존 Ansible SSH 연결을 통해 전달하며 no_log와 diff:false를 적용한다. 이전 guest-ssh-prepare.yml은 실행하지 않는다.

이하 내용은 이전 신규 키 생성안의 기록이다.

관리기 인계 후 어느 노드에서도 동일한 게스트를 조회할 수 있도록 각 관리기 사용자에게 전용 SSH 키를 준비한다. 현재 검증 대상은 ubuntu@guest.example.invalid이다.

`guest-ssh-prepare.yml`을 기존 inventory 계정과 ansible_become=false로 실행한다. 세 컨트롤러의 사용자는 각각 노드별 운영 계정이다. 일부 노드만 제한하여 실행하지 않는다.

1. 각 사용자 홈의 volume-backup-manager-coordinator/ssh에 서로 다른 ED25519 키를 생성한다. 개인키는 생성한 노드를 떠나지 않는다. 기존 키 쌍은 대조 후 재사용하며 불완전하면 중단한다.
2. 이미 조회에 성공한 controller-1의 기존 SSH 접속으로 게스트 공개 호스트키를 읽고 세 공개키를 ubuntu의 authorized_keys에 추가한다. 기존 항목은 보존한다. restrict는 포워딩과 PTY 등을 제한하며 sudo 권한을 축소하는 설정은 아니다.
3. 확인한 공개 호스트키를 각 노드의 전용 known_hosts에 저장한다. 다른 키가 이미 있으면 자동 교체하지 않는다. 일반 사용자 known_hosts는 수정하지 않는다.
4. 갱신한 별도 backup-guest-inspect를 guest-read-check.yml로 배치하고 읽기 조회만 실행한다. 전용 개인키/호스트키를 명시하고 SSH agent 및 일반 SSH 설정을 사용하지 않는다.

관리기 systemd 서비스, DB/etcd 설정, 게스트 서비스 상태와 볼륨 데이터는 변경하지 않는다. VM 내부 자동 재개 장치나 타이머를 설치하지 않는다. 운영 관리기에는 아직 이 접속 경로로 서비스 제어를 연결하지 않았다.

키는 무인 접속용으로 암호문구 없이 생성하고 디렉터리 0700, 파일 0600으로 보호한다. 게스트의 기존 ubuntu 비대화식 sudo 권한을 사용한다. 키 폐기 시에는 해당 공개키의 volume-backup-manager-os-ctlN 주석 항목을 게스트에서 제거해야 한다.
