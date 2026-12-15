# 예약·보존·Slack 운영 설정

현재 Jenkins 수동 전체 백업과 새 볼륨 복원·파일 존재 확인은 실제 환경에서 완료했다. 이번 업데이트는 기존 관리기에 예약, 보존 백업 삭제, Slack 알림 경로를 추가한다. 별도 웹이나 시험 실행 파일은 추가하지 않는다. DB 스키마는 그대로 사용한다.

## 기본 배포

전달 파일은 backup-manager.policy, backupctl.policy, backup-policy.json, backup-policy-deploy.yml, backup-policy.SHA256SUMS다. controller-1의 ~/volume-backup-manager-check에서 체크섬과 playbook 구문을 확인하고 -k -K 및 ansible_become=true로 배포한다. 세 관리기를 한 대씩 교체하며 실패한 노드에서는 이전 바이너리·설정·대상 파일 복원을 시도한다. 기존 backupctl.runtime 경로도 새 CLI로 갱신하므로 수동 실행·status·list 명령은 그대로 사용할 수 있다.

backup-policy.json 기본값은 예약·보존 삭제·Slack 모두 false다. 시간과 연결 정보가 미정인 상태에서 의도치 않은 백업·삭제·외부 메시지를 만들지 않는다. 이 설정으로 배포하면 기존 수동 백업만 유지한다. 실제 백업을 다시 실행할 필요는 없다.

## 설정 항목

| 항목 | 의미 |
|---|---|
| automatic | Jenkins 토요일 전체 백업 예약 활성화 |
| full_time | Asia/Seoul 기준 HH:MM. 현재 미정이므로 빈 값 |
| schedule_since | 예약 처리 시작 기준 RFC3339 시각. 활성화 시점을 쓰면 과거 예약을 소급 실행하지 않음 |
| retention_enabled | 보존 기간 밖의 백업 삭제 활성화 |
| retention_verification | restore: 실제 복구 검증 완료 기록을 요구. metadata: Cinder 메타데이터 검증을 기준으로 보존 정리 |
| slack_enabled | Slack 작업 알림 활성화 |
| slack_settings_file | 각 관리기의 webhook 비밀 파일 경로. 기본 slack.private.json |

정확한 실행 시각을 정하면 backup-policy.json을 수정하고 같은 playbook을 다시 적용한다. 체크섬 검사는 전달 원본을 검증할 때 실행하며, 사용자가 의도적으로 수정한 policy JSON은 원본 체크섬과 달라진다. 정책 변화는 대상 설정 버전을 증가시키고 진행 중인 작업은 원래 버전으로 처리한다.

## 예약 동작

Jenkins 기본 요일은 금요일에서 토요일로 넘어간 토요일이고 증분은 없다. 동일 예약 슬롯으로부터 고정 작업 ID를 만들어 인계·재시작 시 중복 등록을 막는다. 수동 작업은 예약 기준 시각을 이동시키지 않는다. 진행·미해결 작업이 있으면 새 예약 등록을 보류한다. 중단 기간의 누락 예약을 모두 실행하지 않고 최근 예약 한 건으로 모은다. 예약 실패 후 동일 슬롯을 자동 재생성하지 않는다.

MySQL의 월요일 전체·나머지 날 증분·전체 체인 4개 보존 정책 구조는 기존 설정/계산기에 남겨둔다. 실제 MySQL 볼륨과 서비스 제어 방법이 정해지기 전에는 MySQL 실행을 활성화하지 않는다. 체인은 병합하지 않는다.

## 보존 정리

Jenkins는 14일 정책을 사용한다. 최신 정상 백업 하나와 보호 대상의 증분 부모는 기간 밖이어도 보호한다. 삭제 직전에 실제 Cinder 상태·원본 볼륨·has_dependent_backups를 재확인한다. 의존하는 자식이 있거나 관계를 확인할 수 없으면 삭제하지 않는다. 한 번에 한 백업을 삭제하고 완료를 확인한 뒤 다음 후보를 판단한다. 이력은 지우지 않으며 list의 보존_정리에 requested/error/deleted로 표시한다.

원본 볼륨·서비스 준비 방법이 같은 정책 버전들은 같은 보호 범위로 계산하므로 시각만 바꾼 뒤 이전 정상 백업이 정책 밖에 방치되지 않는다. 미해결 작업이 있는 대상은 정리를 보류한다.

기본 검증 기준은 restore다. 이번 파일 존재 확인만으로 RestoreVerified를 true로 바꾸지 않으므로 기본 기준에서는 기존 백업을 보호한다. metadata를 명시적으로 선택하면 메타데이터 검증이 끝난 백업을 기준으로 보존 삭제할 수 있으나 복구 검증 완료로 표시하지 않는다. 삭제 활성화 자체도 별도 retention_enabled=true 설정이 필요하다.

임시 스냅샷 정리 오류는 백업 성공과 분리하며 약 1분 간격으로 최대 3회 처리한다. 원본 볼륨이나 복원 시험 볼륨은 이 정리 대상에 포함되지 않는다.

## Slack

[Slack 공식 Incoming Webhook 절차](https://docs.slack.dev/messaging/sending-messages-using-incoming-webhooks/)에 따라 앱의 Incoming Webhooks를 켜고 알림을 받을 채널에 Webhook을 추가하여 URL을 발급한다. 이 URL은 비밀 정보다. 채팅에 전달하거나 공개 설정에 쓰지 않는다.

controller-1에서 화면에 표시하지 않고 비밀 파일을 준비할 수 있다.

```bash
cd ~/volume-backup-manager-check
python - <<'PY'
import getpass,json,os
from pathlib import Path
os.umask(0o077)
url=getpass.getpass('Slack Webhook URL: ').strip()
if not url.startswith('https://hooks.slack.com/services/'):
    raise SystemExit('Slack Incoming Webhook 주소를 확인하십시오.')
with Path('slack.private.json').open('x') as stream:
    json.dump({'webhook_url':url},stream)
print('비밀 파일 작성 완료')
PY

ansible -i ~/kolla-deploy/multinode 'controller-1:controller-2:controller-3' -k \
  -e '{"ansible_become":false}' -m ansible.builtin.copy \
  -a 'src=./slack.private.json dest=~/volume-backup-manager-coordinator/slack.private.json mode=0600'
```

그 뒤 public backup-policy.json의 slack_enabled=true를 적용한다. 채널 정보나 Slack 봇 토큰은 별도로 받지 않는다. Webhook에 연결된 채널로 보낸다.

알림은 백업 시작·완료·실패·확인 필요·정리 문제다. 정상 Active 전환은 보내지 않는다. 백업 ID와 서비스 재개 필요 여부를 포함하며 자격정보와 인증 응답은 포함하지 않는다. 이전 작업을 소급 알림하지 않는다.

전송 의도 sending을 DB에 기록한 뒤 HTTP 요청을 보내고 sent 또는 unknown을 저장한다. 응답 단절/관리기 인계로 전송 결과가 불명확하면 중복 알림을 피하려고 자동 재전송하지 않는다. Slack 오류는 백업 작업을 실패로 바꾸지 않는다. status의 알림_전송에서 상태를 확인할 수 있다. Webhook 재발급·오류 해결 뒤 새 작업 이벤트부터 전송하며 같은 이벤트의 수동 재전송 명령은 현재 제공하지 않는다.
