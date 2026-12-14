# 기존 OpenStack 데이터 영향 점검

2026-11-13 코드 점검 결과입니다. 실제 서버 데이터·계정·권한을 조회한 결과는 아닙니다.

## 확인 결과와 보완

| 점검 대상 | 결과 |
|---|---|
| Cinder CLI | 인증과 GET 조회만 제공. 생성·삭제·복원·중지는 미구현 |
| 관리기 모의 실행 | 메모리 모의 저장소만 사용. DB 접속 없음 |
| SQL 저장 메서드 | 관리기 전용 다섯 테이블의 SELECT·INSERT·UPDATE만 사용 |
| 스키마 적용 | SQL 파일 보관만 하며 자동 실행 없음 |
| 기존 DB/계정 변경 | CREATE DATABASE·CREATE USER·GRANT·DROP·ALTER·TRUNCATE 실행 코드 없음 |

이전 NewSQL은 임의의 *sql.DB를 받을 수 있어 잘못 지정된 기본 DB를 검사하지 않는 여지가 있었습니다. 외부 생성자를 제거하고, 전용 DB·계정 이름을 검사하는 OpenMariaDB만 제공하도록 보완했습니다. 스키마 파일의 테이블 이름도 volume_backup_manager로 한정했습니다.

## 분리 기준

현재 허용 DB와 계정 이름은 모두 `volume_backup_manager`입니다. 이는 코드의 명시적 격리 기본안이며 서버에 실제 생성했다는 뜻이 아닙니다. cinder·nova·neutron·keystone 등 다른 DB 이름과 root·기존 서비스 계정을 설정하면 접속 전에 거부합니다. 접속 후 SELECT DATABASE()로 실제 선택 DB를 다시 확인하고 불일치면 연결을 닫습니다.

단, 계정 이름 확인은 실제 권한 확인을 대신하지 않습니다. 운영 적용 전 해당 계정에 전용 DB 또는 필요한 네 테이블의 SELECT·INSERT·UPDATE만 부여하는 범위를 검토해야 합니다. 전역 권한·기존 서비스 DB 권한·CREATE·ALTER·DROP·GRANT OPTION은 런타임에 필요하지 않습니다. 실제 생성·권한 부여 명령은 이번에 만들거나 실행하지 않았습니다.

같은 MariaDB/Galera 서버를 사용하므로 메모리·CPU·연결·스토리지·복제 부하는 공유합니다. 논리 DB 분리는 부하나 장애를 물리적으로 분리하지 않습니다. 현재는 연결 수 최대 4·기본 2, 전체 점검 기한 기본 10초로 제한하지만 운영 부하 보장을 의미하지 않습니다.

## 드라이버·접속 확인

공개 Go 모듈 프록시에서 github.com/go-sql-driver/mysql v1.9.3과 간접 의존성 filippo.io/edwards25519 v1.1.0을 내려받고 go.sum에 고정했습니다. 새 MariaDB 서버를 설치한 것이 아닙니다. 모듈 캐시는 프로젝트 .go-mod-cache이며 실제 DB 접속은 하지 않았습니다.

접속 설정은 examples/mariadb.example.json의 서식입니다. 예시 주소는 example.invalid이고 비밀 파일은 생성하지 않았습니다. 비밀번호는 별도 보호 JSON의 password 필드로만 공급합니다. Go의 DSN 문자열을 직접 입력받지 않고 구조화된 드라이버 설정을 사용합니다.

기본 TLS 검증을 사용하고 인증서 검증 생략·자동 평문 fallback은 허용하지 않습니다. 기존 내부 평문 접속이 필요한 경우 allow_plaintext를 명시해야 하며 실제 정책은 아직 확정하지 않았습니다. 사설 CA 연결은 현재 OS 신뢰 저장소에 의존하며 전용 CA 파일 옵션은 미구현입니다. 다중 SQL문·임의 파일 업로드·명시적 cleartext 인증 허용은 끄고 드라이버 내부 원문 로그를 출력하지 않습니다.

`backupctl db-check --settings <파일>`은 드라이버 접속과 SELECT DATABASE()만 수행합니다. DB·테이블이 없으면 자동 생성하지 않습니다. 스키마·실제 권한 범위·Galera 정상성·복제 상태는 이 명령의 검증 범위가 아닙니다. 실제 실행하지 않았으며 서버 자격정보 없이 모의 시험만 수행했습니다.

## 남은 실제 적용 조건

운영 접속 주소·TLS·계정·전용 DB·테이블 적용 범위와 권한을 구체화한 뒤 서버 적용을 별도로 검토해야 합니다. 기존 OpenStack 계정을 재사용하거나 Galera 설정을 수정할 필요는 없습니다. SQL 동시성·복제·연결 전환은 실제 환경에서 아직 검증하지 않았습니다.

공식 근거: [Go MySQL 드라이버](https://github.com/go-sql-driver/mysql), [MariaDB 권한 범위](https://mariadb.com/docs/server/reference/sql-statements/account-management-sql-statements/grant). SQL·설정 이름·제한은 이 환경을 위한 자체 설계입니다.
