# Galera 저장 계층

## 현재 구현

`internal/statestore/sql.go`는 호출자가 전달하는 database/sql 연결로 대상 설정·작업·백업을 저장·조회합니다. 기존 Memory와 별도로 context·오류·갱신 버전을 포함하는 Repository 규약을 제공합니다. 관리기·CLI를 SQL 저장소로 전환하지 않았습니다.

| 테이블 | 역할 |
|---|---|
| backup_leadership | etcd 소유자·세대와 저장 트랜잭션 충돌 감지용 revision |
| backup_target_versions | 대상 설정을 버전별로 추가 저장. 기존 버전 덮어쓰기 없음 |
| backup_jobs | 요청 식별자·설정 버전·진행 상태·스냅샷/백업 ID·재개 필요 표시 |
| backup_records | Cinder 백업 ID·원본 볼륨·작업·데이터 시점·상태·검증 정보 |
| backup_job_events | 작업·백업 기록 갱신 이벤트 종류와 시각 |

별도 관리기 DB·계정에서 사용할 스키마 파일은 `internal/statestore/schema.sql`에 있습니다. DB·계정·테이블 생성이나 스키마 자동 적용 기능은 없습니다. DDL은 실행되지 않았으며 기존 OpenStack 테이블을 변경하지 않았습니다. DDL은 MariaDB에서 암묵 커밋되므로 실제 적용 시 중간 실패·버전 관리를 별도로 마련해야 합니다.

## 저장 규칙

후속 권한 연결: SQL 변경 메서드는 WithAuthority로 활성화한 저장소만 허용하며 매 트랜잭션에서 backup_leadership을 실제 갱신합니다. 아래 초기 저장 규칙에 더해 docs/job-handover.md의 권한·세대 규칙을 적용합니다. DB 스키마는 아직 적용하지 않았습니다.

- 작업 요청 키의 UNIQUE는 같은 요청의 재등록을 막기 위한 제약입니다. 대상 이름을 포함하는 안정된 요청 키가 필요합니다.
- 미해결 작업은 active_target에 대상 이름을 넣어 UNIQUE로 충돌을 감지합니다. 정상 종료나 확정 실패에만 NULL로 해제합니다. 확인필요·복구필요는 차단을 유지합니다. 이미 완료·실패한 작업의 재갱신은 거부합니다.
- 작업 저장은 기대 revision과 일치하는 행만 갱신합니다. 수정 행이 0이면 충돌 오류를 반환하며 새 기록으로 덮어쓰지 않습니다. 이것은 etcd 실행 권한 검증을 대신하지 않습니다.
- 작업 등록·갱신과 이벤트 추가는 같은 트랜잭션입니다. 이벤트 실패 시 롤백합니다. 커밋 응답 불명은 ErrCommitUnknown이며 자동 재실행하지 않습니다. 외부 API 호출은 DB 트랜잭션 안에서 수행하지 않습니다.
- 백업 기록의 작업·대상 연결을 확인하고 업데이트는 ID·작업·대상·볼륨·데이터 시점·revision이 같을 때만 허용합니다. 부모 정보 미제공은 nil을 유지합니다.
- 조회는 대상별 최대 1000개입니다. 초과·형식 오류·잘못된 대상이 있으면 부분 결과를 반환하지 않습니다. 대규모 이력 페이지 조회와 이벤트 조회 명령은 후속입니다.
- DB 원본 오류는 출력하지 않습니다. 현재는 중복키·일반 SQL 오류를 세부 코드로 구분하지 않고 저장 실패로 반환하므로 실제 드라이버 연결 단계에서 오류 분류를 보완해야 합니다.

## 아직 필요한 부분

후속 연결 보완: mariadb.go에 go-sql-driver/mysql 기반 OpenMariaDB와 전용 DB·계정 제한, SELECT DATABASE() 점검을 추가했습니다. 임의 DB를 받던 공개 NewSQL 생성자는 제거했습니다. DB·계정·테이블 생성은 하지 않습니다. 아래 드라이버 연결 미구현은 이전 단계 기록이며 현재 상태는 openstack-data-isolation.md를 우선합니다.

실제 MariaDB Go 드라이버·DSN·TLS·비밀 파일·접속 풀 설정과 연결 상태 확인은 미구현입니다. SQLStore는 *sql.DB를 받는 계층이므로 현 상태만으로 운영 DB에 연결되는 실행 프로그램이 아닙니다. 드라이버 의존성을 임의로 다운로드하지 않았습니다.

Galera의 커밋 충돌·read-after-write·접속 노드 전환·클러스터 비정상 상태, SQL 방언·인덱스·제약 실제 동작은 실서버에서 검증하지 않았습니다. 특히 UNIQUE 제약이 실제 동시 트랜잭션을 하나만 성공시키는지와 충돌 후 처리 시험이 필요합니다. 모의 드라이버는 SQL 엔진이나 Galera를 대체하는 검증이 아닙니다.

실제 연결 전 최소 권한 계정과 전용 DB, 스키마 적용 범위, 기존 서비스 영향, 인증정보 전달·복구 방식을 구체화해야 합니다. etcd 세대에 따른 저장 권한 차단·인계 규약·장애 후 서비스 재개 연결도 후속입니다. 현재 쿼럼 운영·분산 실행 방지가 완성됐다고 판단하지 않습니다.

## 근거

[Galera 트랜잭션 검증](https://mariadb.com/docs/galera-cluster/galera-architecture/certification-based-replication), [MariaDB CREATE TABLE](https://mariadb.com/docs/server/reference/sql-statements/data-definition/create/create-table), [Go database/sql](https://pkg.go.dev/database/sql)을 바탕으로 작성한 환경 맞춤 저장 계층입니다. 스키마는 실제 구문을 사용한 자체 설계이며 설치 서버 적용 검증은 미수행입니다.
