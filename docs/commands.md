# 명령 명세

| 현재 명령 | 입력 | 출력·결과 |
|---|---|---|
| backupctl defaults | 추가 인자 없음 | 미활성 기본 정책 JSON, 성공 종료 0 |
| backupctl db-check --settings <파일> | 전용 DB 접속 설정 | 접속·선택 DB 이름만 확인. DDL·데이터 쓰기 없음 |
| backupctl status --connection <파일> [대상] | 외부 설정·선택 대상 | 현재 Cinder 볼륨 상태. 대상 생략 시 등록 대상 조회 |
| backupctl list --connection <파일> <대상> | 외부 설정·대상 | 해당 볼륨의 Cinder 백업 목록 |
| backupctl status --settings <파일> <대상> | 전용 DB 접속 설정·대상 | 관리기에 저장된 작업 상태·자원 ID·서비스 재개 필요·설정 버전 |
| backupctl list --settings <파일> <대상> | 전용 DB 접속 설정·대상 | 관리기에 저장된 백업 이력·데이터 시점·방식·검증 결과 |
| backup-manager --simulate | 추가 인자 없음 | 정상·백업 응답 단절·생성 후 인계의 통합 모의실행 JSON, 성공 종료 0 |
| 다른 호출 | 해당 없음 | 미구현 안내, 종료 2 |

설정·인증·조회 실패는 종료 1, 명령·인자·대상 오류는 종료 2입니다. 옵션은 대상 이름보다 먼저 지정합니다. --connection과 --settings는 동시에 지정할 수 없습니다. --connection의 status는 Cinder 현재 상태만, --settings의 status는 DB에 저장된 작업 이력을 제공합니다. 실시간 서비스 상태·Active 상태·최신 작업의 자동 선정은 제공하지 않습니다. list의 available과 메타데이터 검증 완료는 복원 검증 완료가 아닙니다. 부분 조회 실패는 정상 JSON으로 출력하지 않습니다.

접속 설정은 connection-settings.md를 참조하십시오. defaults와 --simulate는 인증하지 않습니다. --connection은 실제 설정으로 사용자가 실행할 때 Keystone 인증 POST와 Cinder GET을 수행합니다. --settings는 기존 전용 MariaDB 설정을 사용하며 DB 이름 확인과 이력 SELECT만 수행합니다. etcd 실행 권한 획득·DB 생성·스키마 적용·데이터 변경은 수행하지 않습니다. 이번에는 실제 서버에 실행하지 않았습니다. run·생성·삭제·복원 명령은 미구현입니다.

관리기 이력 조회 예시(실행하지 않은 명세):

```sh
backupctl status --settings /etc/volume-backup-manager/mariadb.json mysql
backupctl list --settings /etc/volume-backup-manager/mariadb.json jenkins
```

--settings에서는 대상 이름을 반드시 지정합니다. 현재 대상 설정 파일에 없는 과거 대상도 조회할 수 있습니다. 빈 배열은 해당 대상의 저장 이력이 없다는 뜻이며, 대상이 유효하게 구성됐거나 서비스가 정상이라는 의미가 아닙니다. 조회는 대상별 최대 1000개이며 초과 시 오류입니다. 정렬은 저장소의 ID 순서이고 최신 순서를 보장하지 않습니다. 부모 ID·증분 여부의 null은 정보 미제공입니다. 과거 검증 결과가 비어 있으면 미기록으로 표시합니다. DB에 기록된 값이므로 현재 Cinder 자원이 남아 있는지까지 확인하지 않습니다.
