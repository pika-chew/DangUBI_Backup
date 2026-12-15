# 운영 설정

실제 주소, 계정, 볼륨 ID, 인증서 지문은 Git 작업 디렉터리 밖에 보관합니다.

- 배포 준비용 설정은 [site.example.json](../examples/site.example.json)을 참고해 배포 노드의 `~/volume-backup-manager-check/site.private.json`에 작성합니다. 파일 권한은 `0600`으로 설정합니다. 기존 배포 준비 스크립트를 옮길 때는 `deploy/site_settings.py`도 같은 디렉터리에 둡니다.
- Ansible의 노드 이름은 기존 인벤토리와 일치시킵니다. 배포 명령에 `-e @"$HOME/volume-backup-manager-check/site.private.json"`을 추가합니다.
- 자동 실행 시각과 보존 조건은 `deploy/backup-policy.json`을 복사한 비공개 파일에 입력하고 정책 플레이북의 `vbm_policy_file`에 그 절대 경로를 지정합니다.
- Cinder 볼륨 ID는 기존 `backup-targets.json`에서 읽습니다. 초기 배포 준비 도구는 이 값이 `vbm_jenkins_volume_id`와 같은지 확인합니다. 기존 MariaDB와 Cinder 설정 파일의 형식은 그대로 사용합니다.

## 기존 관리기 갱신

새 바이너리 적용 전에 세 관리기 디렉터리에 [jenkins-guest.example.json](../examples/jenkins-guest.example.json) 형식의 `jenkins-guest.private.json`을 만듭니다. 기존 게스트의 SSH 접속 주소와 파일시스템 UUID를 넣고 관리기 사용자 소유와 권한 `0600`을 적용합니다. 관리기는 해당 파일이 있는 디렉터리의 `ssh/id_ed25519`와 `ssh/known_hosts`를 사용합니다.

게스트 파일은 기본적으로 관리기 `settings.json` 옆에서 찾습니다. 다른 경로는 `backup.jenkins_guest_file`로 지정합니다. 설정이 없거나 잘못되면 백업 실행을 시작할 수 없습니다.

교체 전후에 `backupctl db-check --settings <MariaDB 설정>`과 `backupctl status --connection <Cinder 설정> jenkins`로 접속과 볼륨 조회를 확인합니다. 새 바이너리의 게스트 조회는 관리기 사용자로 `backup-guest-inspect`를 실행해 확인할 수 있습니다.
