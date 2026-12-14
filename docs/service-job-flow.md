# 서비스 제어와 작업 인계

2026-11-16 결정: VM 독립 보호장치는 제외한다. 관리기 DB 기록과 새 Active의 상태 대조·재개를 사용한다. 이전의 VM 타이머 확보를 전제로 한 설명은 적용하지 않는다.

Controller는 PrepareControl → Stop → Flush, 이후 Resume → Healthy → CompleteControl 순서다. 관리기는 PrepareControl 전에 재개 필요를 영속 저장한다. Jenkins 제어부는 명령 요청과 결과를 같은 작업의 ServiceControl JSON에 추가한다.

변경 명령은 먼저 요청 이력을 저장한 뒤 실행한다. 실행 권한 상실·DB 쓰기 실패는 다음 명령을 차단한다. 결과 불명은 같은 명령을 다시 보내지 않고 기존 단발 실행을 조회한다. 정상 종료 미확인 시 동결하지 않으며, 기존 동결이 끝나기 전에 재시작하지 않는다.

인계받은 관리기는 미해결 작업의 재개 필요를 보고 Resume을 수행할 수 있다. 대상 식별자·컨테이너 ID와 기존 stop/freeze 결과를 대조하고, 안전하게 해제·재개된 뒤 healthy를 확인한다. 그 후에만 상위 작업의 재개 필요를 해제한다. 원본 작업이 불명확하면 확인필요 상태를 유지한다.

ProcessService는 제어부가 같은 작업에 기록한 ServiceControl 변경만 병합하고 최신 revision으로 상위 상태를 저장한다. 제어 이력 외의 작업 필드가 바뀌었으면 충돌로 중단한다. 제어부가 이력을 저장하는 동안 새 세대가 등장해도 SQLStore 권한 검사는 유지된다.

운영 --coordinate는 여전히 권한/DB 상태 확인만 수행한다. 새 제어부는 로컬 모의시험 단계이며 실제 서비스 명령과 운영 활성화는 별도다. 상세는 jenkins-service-control.md를 참조한다.
