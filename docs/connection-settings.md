# 수동 조회 접속 설정

현재는 JSON만 지원합니다. clouds.yaml·셸 OS_* 자동 읽기는 미구현입니다. 실제 계정·자격정보 파일은 아직 생성하거나 사용하지 않았습니다.

## 세 가지 파일

- 접속 설정: auth_url, project_id, region, interface, allow_http, credentials_file, targets_file, timeout_seconds.
- 대상 설정: backupctl defaults와 같은 대상 배열. 조회할 volume_id를 지정하며 시각 미정이면 automatic=false 유지.
- 자격정보: 별도 비밀 JSON. 일반 접속 설정에 비밀번호를 넣으면 알 수 없는 필드로 거부.

examples/connection.example.json은 example.invalid 주소를 쓰는 서식이며 실제 설정이 아닙니다. 경로는 접속 설정 파일의 디렉터리 기준입니다. 전체 인증·조회 제한시간은 기본 30초, 1~600초 허용이며 API별 기본 15초와 별도 적용됩니다.

## 자격정보 형식과 보호

password는 method=password와 user_id·password 또는 username·user_domain·password를 지정합니다. application credential은 method=application_credential과 application_credential_id·application_credential_secret을 지정합니다. 두 방식을 섞지 않습니다. 비밀값 명령 인자 옵션은 없습니다.

파일을 접근 제한된 위치와 권한으로 먼저 준비해야 합니다. Linux에서는 그룹·다른 사용자 접근 권한이 있으면 거부하므로 0600 또는 더 제한된 권한을 사용합니다. Windows ACL은 코드가 확인하지 않으므로 OS에서 제한해야 합니다. JSON은 평문 저장이며 암호화된 비밀 저장소가 아닙니다. 상위 디렉터리와 파일 소유권의 신뢰성은 운영 환경에서 관리해야 합니다.

심볼릭 링크·일반 파일이 아닌 입력, 파일 교체가 감지된 입력, 알 수 없는 필드·추가 JSON·64KiB 초과는 거부합니다. 오류에 파일 내용·실제 경로를 출력하지 않습니다. 매 인증 시 파일을 다시 읽되 유효 토큰은 만료 전 갱신 또는 401까지 재사용합니다. *.private.json 제외 규칙은 실제 접근 보호를 대신하지 않습니다.

## 명령 형태

```text
backupctl status --connection /보호된경로/connection.json jenkins
backupctl list --connection /보호된경로/connection.json jenkins
```

경로는 자리표시자이며 실제 운영 실행 지시가 아닙니다. Go 소스에서는 프로젝트 루트의 `go run ./cmd/backupctl` 뒤에 같은 인자를 전달합니다. status에서 대상을 생략하면 등록 대상을 조회하고 볼륨 미설정은 미설정으로 표시합니다. list는 대상이 필수이며 볼륨 미설정이면 인증 전 차단합니다.

파일 읽기·명령은 자체 Go 코드입니다. 서버 인증·조회 근거는 openstack-authentication.md와 cinder-read-api.md의 공식 API입니다. 실제 클러스터 성공은 미검증입니다.
