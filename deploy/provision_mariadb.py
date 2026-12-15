"""서버에서 수동 실행하는 계정 준비 도구입니다. Go 관리기와 자동 실행되지 않습니다."""
import getpass
import json
import os
from pathlib import Path
from site_settings import load_site
import secrets
import subprocess


USER = "volume_backup_manager"


def account_sql(password, hosts):
    if len(password) != 64 or any(c not in "0123456789abcdef" for c in password):
        raise ValueError("자동 생성 암호 형식이 올바르지 않습니다")
    return "\n".join(
        f"CREATE USER '{USER}'@'{host}' IDENTIFIED BY '{password}' REQUIRE SSL;\n"
        f"GRANT SELECT, INSERT, UPDATE ON {USER}.* TO '{USER}'@'{host}';"
        for host in hosts
    )


def run_sql(root_password, sql):
    # 암호와 SQL은 명령 인자가 아닌 파이프로 전달합니다. 출력에 암호를 포함하지 않습니다.
    command = ["sudo", "-n", "docker", "exec", "-i", "mariadb", "sh", "-c",
               "IFS= read -r MYSQL_PWD; export MYSQL_PWD; "
               "exec mariadb --user=root --batch --skip-column-names"]
    result = subprocess.run(command, input=root_password + "\n" + sql + "\n",
                            text=True, capture_output=True, timeout=60)
    if result.returncode:
        raise RuntimeError("DB 명령 실패. 원본 오류는 암호 노출 방지를 위해 출력하지 않습니다")
    return result.stdout.strip()


def write_private(path, value):
    fd = os.open(path, os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600)
    with os.fdopen(fd, "w") as stream:
        json.dump(value, stream, ensure_ascii=False, indent=2)


def main():
    site = load_site(Path.home() / "volume-backup-manager-check")
    hosts = tuple(entry["address"] for entry in site["vbm_nodes"].values())
    directory = Path.home() / "volume-backup-manager-check" / "mariadb-connection"
    if directory.exists() or directory.is_symlink():
        raise RuntimeError("설정 디렉터리가 이미 있습니다. 기존 파일과 계정을 덮어쓰지 않습니다")
    root_password = getpass.getpass("MariaDB root 암호(화면에 표시되지 않음): ")
    if not root_password or "\n" in root_password or "\r" in root_password:
        raise RuntimeError("root 암호 입력을 확인하십시오")
    preflight = run_sql(root_password, """
SELECT COUNT(*) FROM information_schema.TABLES
WHERE TABLE_SCHEMA='volume_backup_manager' AND TABLE_NAME IN
('backup_jobs','backup_job_events','backup_leadership','backup_records','backup_target_versions');
SELECT COUNT(*) FROM mysql.user WHERE User='volume_backup_manager';
SELECT VARIABLE_VALUE FROM information_schema.GLOBAL_STATUS WHERE VARIABLE_NAME='WSREP_CLUSTER_STATUS';
SELECT VARIABLE_VALUE FROM information_schema.GLOBAL_STATUS WHERE VARIABLE_NAME='WSREP_LOCAL_STATE_COMMENT';
SELECT @@have_ssl;
""")
    if preflight.splitlines() != ["5", "0", "Primary", "Synced", "YES"]:
        raise RuntimeError("테이블·동명 계정·Galera·TLS 사전 조건이 예상과 다릅니다. 변경하지 않았습니다")
    password = secrets.token_hex(32)
    directory.mkdir(mode=0o700)
    # 계정 생성 중 일부만 적용돼도 같은 암호를 복구할 수 있게 비밀 파일을 먼저 보관합니다.
    write_private(directory / "mariadb.private.json", {"password": password})
    write_private(directory / "mariadb.json", {
        "host": site["vbm_db_vip"], "port": 3306,
        "database": USER, "username": USER,
        "credentials_file": "mariadb.private.json", "allow_plaintext": False,
        "max_open_connections": 2, "timeout_seconds": 10,
    })
    run_sql(root_password, account_sql(password, hosts))
    report = run_sql(root_password, """
SELECT User,Host,ssl_type FROM mysql.user WHERE User='volume_backup_manager' ORDER BY Host;
SELECT GRANTEE,PRIVILEGE_TYPE FROM information_schema.SCHEMA_PRIVILEGES
WHERE TABLE_SCHEMA='volume_backup_manager' ORDER BY GRANTEE,PRIVILEGE_TYPE;
SHOW GLOBAL VARIABLES WHERE Variable_name IN ('ssl_ca','ssl_cert');
""")
    print("전용 계정과 접속 설정 준비 완료. 암호는 출력하지 않습니다.")
    print(report)
    print("설정 경로:", directory / "mariadb.json")
    print("TLS 인증서 신뢰·VIP 경유 접속은 아직 검증하지 않았습니다.")


if __name__ == "__main__":
    try:
        main()
    except (RuntimeError, OSError, subprocess.TimeoutExpired) as error:
        print("준비 중단:", str(error) if isinstance(error, RuntimeError) else "파일·명령·제한시간 오류")
        print("일부 계정이 생성됐을 수 있습니다. 재실행·설정 삭제 없이 결과를 확인하십시오.")
        raise SystemExit(1)
