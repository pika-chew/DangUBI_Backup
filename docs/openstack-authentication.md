# OpenStack 인증과 프로젝트 검증

현재 범위는 라이브러리 연결과 메모리 HTTP 시험입니다. 실제 계정 생성·인증 토큰 발급·클러스터 조회·자격정보 파일 작성은 수행하지 않았습니다. 명령줄의 defaults·모의 실행도 인증을 호출하지 않습니다.

## 연결 흐름

```text
외부 자격정보 공급 함수
    ↓
Keystone POST /v3/auth/tokens
    ↓
응답 프로젝트·토큰·유효기간 확인
    ↓
카탈로그에서 리전·인터페이스가 맞는 Cinder v3 접속점 선택
    ↓
검증한 접속점으로 Cinder GET 조회
```

인증 방식은 password 또는 application_credential을 명시해야 합니다. 두 방식을 혼합하거나 기본 관리자 계정을 가정하지 않습니다. password는 사용자 ID 또는 이름·도메인을 사용하며 요청 scope에 기대 프로젝트 ID를 지정합니다. application credential은 ID·secret을 사용하고 자체 프로젝트 귀속을 응답에서 확인하며 별도 scope는 덧붙이지 않습니다. 두 방식을 코드가 지원한다는 뜻이며 운영 인증 정책은 아직 확정하지 않았습니다.

토큰은 구조체 출력에 포함하지 않고 메모리에만 보관합니다. 비밀값을 정책·일반 로그·오류에 출력하지 않습니다. 호출자가 자격정보를 공급하며 보호된 파일·환경변수·비밀 저장소 연결과 실제 자격정보 권한 검사는 후속 작업입니다.

## 검증·갱신 규칙

- 응답 project.id가 기대 프로젝트와 다르면 거부합니다.
- X-Subject-Token이 없거나 유효기간이 1분 이하이면 거부합니다. 1분은 현재 갱신 여유 상수이며 백업 중단시간 설정과는 무관합니다.
- 카탈로그의 volumev3 또는 block-storage 유형, 지정 리전, internal/public 인터페이스로 선택합니다. 서로 다른 접속점이 여러 개이면 임의 선택하지 않습니다.
- 현재는 /v3/{project_id} 경로만 허용합니다. 프로젝트 없는 endpoint·다른 경로 prefix·미치환 placeholder는 지원하지 않습니다.
- HTTPS가 기본이며 내부 HTTP는 명시한 경우만 허용합니다. TLS 검증을 끄는 옵션은 추가하지 않았습니다. 인증·조회 모두 리다이렉트를 따라가지 않습니다.
- 동시 인증은 한 번으로 직렬화하고 정상 세션은 재사용합니다. 만료 1분 전부터 자격정보 공급자를 다시 호출해 갱신합니다.
- Cinder GET 401이면 거부된 토큰의 캐시를 제거하고 재인증·동일 GET을 한 번만 재시도합니다. 다시 401이거나 Keystone 인증 실패면 중단합니다. 403·일반 서버 오류는 자동 반복하지 않습니다.
- 갱신 후 endpoint가 달라지면 Reader 재구성을 요구합니다. 이전 endpoint에 갱신 토큰을 보내지 않습니다.

기대 프로젝트 검증은 실제 조회 권한·백업 생성 권한·장시간 per_user 백업 성공까지 검증한 것이 아닙니다. 토큰이 관리자 역할을 가졌는지 제한하는 정책도 현재 추가하지 않았습니다. 운영용 최소 권한 설계는 별도입니다.

## 시간·오류 범위

인증 HTTP 제한시간은 기본 15초이며 Options로 바꿀 수 있습니다. 전체 인증+조회+목록 수집 기한은 context로 지정해야 합니다. 인증 실패 응답은 HTTP 상태만 출력하고 본문·비밀값·접속 주소를 출력하지 않습니다. 잘못된 프로젝트·카탈로그·기간 오류는 민감한 실제 값을 넣지 않는 한국어 메시지로 반환합니다.

## 공식 근거

[Keystone API v3](https://docs.openstack.org/api-ref/identity/v3/index.html)의 password/application credential 인증, X-Subject-Token, 프로젝트·카탈로그 응답과 [Cinder API v3](https://docs.openstack.org/api-ref/block-storage/v3/index.html)의 GET 조회를 바탕으로 작성한 자체 Go 코드입니다. 실제 설치 서버의 인증 정책·catalog 서비스 유형·응답 필드와는 아직 대조하지 않았습니다.
# 실제 카탈로그 호환 수정(2026-11-15)

실제 RegionOne/internal의 block-storage 주소가 http://10.10.0.10:8776/v3인 것이 확인됐다. 이 프로젝트 생략형을 거부하던 코드 오류를 수정했다. /v3 또는 /v3/는 인증 토큰에서 확인한 프로젝트 ID를 붙여 내부 조회 주소로 정규화하고, 기존 /v3/동일프로젝트 주소도 허용한다. 다른 프로젝트·추가 자원 경로·쿼리·사용자정보·미허용 HTTP는 계속 거부한다. OpenStack 카탈로그는 변경하지 않는다.

근거: [Cinder 공식 API 버전 이력 3.67](https://docs.openstack.org/cinder/latest/contributor/api_microversion_history.html)은 URL의 프로젝트 ID 생략을 지원한다고 명시한다. 프로젝트가 포함된 요청 주소도 계속 사용할 수 있다. 모의 인증 응답과 block-storage 기본 주소에서 프로젝트가 고정된 GET 경로를 시험했다. 실제 서버에서 수정본 조회 성공은 아직 확인하지 않았다.
