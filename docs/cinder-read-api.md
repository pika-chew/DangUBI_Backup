# Cinder 읽기 전용 연결

## 현재 기능

| Go 메서드 | API |
|---|---|
| GetVolume | GET /v3/{project_id}/volumes/{id} |
| GetSnapshot | GET /v3/{project_id}/snapshots/{id} |
| GetBackup | GET /v3/{project_id}/backups/{id} |
| ListBackups | GET /v3/{project_id}/backups/detail |

생성·삭제·복원 요청은 구현하지 않았습니다. 기존 Client 인터페이스는 향후 쓰기 기능의 규약이며 ReadClient가 그 규약을 구현하는 것은 아닙니다. CLI status/list에는 인증된 Reader를 연결했으며 관리기 모의 실행은 외부 연결 없이 유지합니다. 실제 서버 조회는 미수행입니다.

## 접속·인증

직접 NewReader를 호출하면 프로젝트 경로를 포함한 v3 endpoint와 기대 프로젝트 ID, 토큰 공급 함수를 받으며 경로만 검사합니다. NewAuthenticatedReader는 openstackauth를 사용해 인증 응답의 프로젝트·유효기간·카탈로그를 검증한 뒤 Reader를 구성합니다. 운영 연결에서는 이 검증된 경로를 사용해야 합니다. 실제 서버 접속은 미수행입니다.

토큰은 요청 헤더에만 사용하고 오류에 출력하지 않습니다. 인증 연결은 만료 전 갱신과 GET 401 시 한 번의 재인증을 지원합니다. 그 외 자동 재시도는 없습니다. 보호된 자격정보 파일 연결은 후속 단계입니다. HTTP 기본 제한시간은 15초이며 Options로 변경 가능합니다. 인증·목록 전체의 기한은 호출자가 context로 지정해야 합니다. 자세한 규칙은 openstack-authentication.md에 있습니다.

HTTPS를 기본 요구하며 내부 HTTP는 AllowHTTP를 명시한 경우만 허용합니다. 프로젝트 ID·자원 ID로 경로를 변경하는 입력과 URL 내 자격정보·query·fragment는 거부합니다. 리다이렉트를 따라가지 않습니다. 오류에는 상태 코드만 분류하고 서버 응답 본문·접속 주소·토큰 공급 오류 원문을 넣지 않습니다. 서버가 제공하는 fail_reason은 비밀값 노출 방침을 정하기 전까지 필드에 수집하지 않습니다.

## 목록·정보 완전성

프로젝트 백업 상세 목록을 ID 오름차순·marker로 조회하며, 빈 페이지까지 수집한 뒤 볼륨 ID로 필터링합니다. 다른 볼륨만 있는 중간 페이지도 건너뛰지 않습니다. 중복 ID·필드 누락·중간 요청 실패·페이지 상한에 도달하면 부분 결과를 반환하지 않습니다. 응답 최대 크기는 요청별 4MiB, 최대 1000페이지입니다.

목록 수집은 DB 스냅샷 트랜잭션이 아니므로 동시 생성·삭제에 의한 변동까지 해결하지 않습니다. 실제 보존 정리 전 재수집·대조가 필요합니다. 설치 서버의 필터·정렬·응답 필드 지원은 실환경에서 아직 확인하지 않았습니다.

is_incremental·has_dependent_backups·parent_id는 포인터로 표현해 미제공 값을 false나 부모 없음으로 오해하지 않습니다. parent_id는 실제 API 응답에서 제공되지 않을 수 있습니다. 전체 부모 그래프를 확보할 방법을 결정하기 전 이 목록을 retention.Build에 자동 전달하지 않습니다. Cinder available도 관리기의 검증 완료로 변환하지 않습니다.

## 시험·공식 근거

볼륨·스냅샷·백업 조회, 목록 페이지 순회·로컬 필터, 중간 오류·반복 페이지 거부, 인증·권한·없음·서버 오류 분류, 비밀값 오류 억제, 리다이렉트 거부, 응답 형식·ID 검증, 취소·시간 제한·응답 크기를 메모리 HTTP 전송으로 시험했습니다. 실제 네트워크·서비스 연결 시험은 아닙니다.

[Cinder API v3 공식 명세](https://docs.openstack.org/api-ref/block-storage/v3/index.html)의 조회 경로와 [Keystone API v3](https://docs.openstack.org/api-ref/identity/v3/index.html)의 X-Auth-Token 헤더를 근거로 작성한 자체 Go 클라이언트입니다. 공식 SDK를 설치한 것이 아니며 서버 설정을 바꾸지 않습니다.
