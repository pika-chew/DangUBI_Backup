"""기존 접속 정보를 재사용하여 운영 백업 배포 설정만 준비합니다."""
import json
import os
from pathlib import Path
from site_settings import load_site


def main():
    os.umask(0o077)
    work = Path.home() / "volume-backup-manager-check"
    site = load_site(work)
    connection_path = work / "cinder-read-check/connection.json"
    connection = json.loads(connection_path.read_text())
    def resolve(value):
        path = Path(value)
        return path if path.is_absolute() else connection_path.parent / path
    credentials = resolve(connection["credentials_file"])
    if credentials.is_symlink() or not credentials.is_file() or credentials.stat().st_mode & 0o077:
        raise RuntimeError("기존 OpenStack 비밀 파일 권한을 확인하십시오")
    targets = json.loads(resolve(connection["targets_file"]).read_text())
    jenkins = next(t for t in targets if t["name"] == "jenkins")
    if jenkins["volume_id"] != site["vbm_jenkins_volume_id"]:
        raise RuntimeError("기존에 확인한 Jenkins 볼륨과 다릅니다")
    jenkins = dict(jenkins, version=max(2, jenkins["version"]+1), automatic=False,
                   preparation="jenkins-stop-freeze", incremental=False)
    root = work / "backup-runtime-staging"
    if root.exists() or root.is_symlink():
        raise RuntimeError("backup-runtime-staging이 이미 있어 덮어쓰지 않습니다")
    root.mkdir(mode=0o700)
    # 인증 내용은 각 노드에 배포할 비밀 파일에만 기록하며 출력하지 않습니다.
    secret = credentials.read_bytes()
    for node in site["vbm_nodes"]:
        directory = root / node
        directory.mkdir(mode=0o700)
        (directory / "openstack.private.json").write_bytes(secret)
        (directory / "jenkins-guest.private.json").write_text(json.dumps(site["vbm_guest"], indent=2), encoding="utf8")
        (directory / "backup-targets.json").write_text(json.dumps([jenkins], ensure_ascii=False, indent=2))
        values = dict(connection, credentials_file="openstack.private.json", targets_file="backup-targets.json")
        (directory / "cinder-connection.json").write_text(json.dumps(values, indent=2))
    print("세 관리기의 수동 백업 설정 준비 완료. 비밀 값은 출력하지 않습니다.")
    print("예약과 보존 삭제는 비활성입니다. 아직 서비스를 변경하거나 백업하지 않았습니다.")


if __name__ == "__main__":
    try:
        main()
    except Exception as error:
        print("배포 설정 준비 중단:", error)
        raise SystemExit(1)
