"""수동 상주 검증용 노드별 파일을 준비합니다. 원격 실행·DB 변경은 없습니다."""
import json
import os
from pathlib import Path
import secrets
import shutil
import subprocess

NODES = {
    "os-ctl1": ("10.10.0.11", "2119f087f5c303b6433e5fc8c3d4b1de98d4f6267f64d46e031a5a16ee8fb610"),
    "os-ctl2": ("10.10.0.12", "81ed463096735d4b7108b3d810ee7959e4f4dfe9f595385c85b46988dc940951"),
    "os-ctl3": ("10.10.0.13", "71ffaf658fac36558c0221fb56c47765e06e00d465489d24b58638a32fc2e1e4"),
}


def node_settings(node):
    return {"node_id": node, "endpoints": [f"https://host:2379".replace("host", address)
            for address, _ in NODES.values()], "ca_file": "ca-cert.pem",
            "certificate_file": "client-cert.pem", "key_file": "client-key.pem",
            "database_settings": "mariadb.json", "lease_ttl_seconds": 15,
            "request_timeout_seconds": 3, "validation_interval_seconds": 3}


def main():
    os.umask(0o077)
    work = Path.home() / "volume-backup-manager-check"
    staging = work / "coordinator-staging"
    if staging.exists() or staging.is_symlink():
        raise RuntimeError("coordinator-staging이 이미 있습니다. 덮어쓰지 않습니다")
    binary = work / "backup-manager.coordinator"
    pki = work / "etcd-pki"
    original = json.loads((work / "mariadb.os-ctl1.pin.json").read_text())
    secret = Path(original["credentials_file"])
    if not secret.is_absolute():
        secret = work / secret
    for path in (binary, secret, pki / "ca-cert.pem", pki / "ca-key.pem"):
        if path.is_symlink() or not path.is_file():
            raise RuntimeError("원본 실행 파일·인증서·비밀 파일을 확인하십시오")
    if original.get("database") != "volume_backup_manager" or original.get("username") != "volume_backup_manager":
        raise RuntimeError("전용 DB 설정이 아닙니다")
    staging.mkdir(mode=0o700)
    def openssl(*args):
        subprocess.run(["openssl", *map(str, args)], check=True, timeout=30)
    for node, (address, pin) in NODES.items():
        directory = staging / node
        directory.mkdir(mode=0o700)
        shutil.copyfile(binary, directory / "backup-manager")
        (directory / "backup-manager").chmod(0o700)
        shutil.copyfile(secret, directory / "mariadb.private.json")
        shutil.copyfile(pki / "ca-cert.pem", directory / "ca-cert.pem")
        key = directory / "client-key.pem"
        request = directory / "client.csr"
        extension = directory / "client-ext.cnf"
        extension.write_text("basicConstraints=critical,CA:FALSE\nkeyUsage=critical,digitalSignature\nextendedKeyUsage=clientAuth\n")
        openssl("genrsa", "-out", key, "3072")
        openssl("req", "-new", "-key", key, "-out", request,
                "-subj", f"/CN=backup-manager-{node}")
        openssl("x509", "-req", "-sha256", "-days", "365", "-in", request,
                "-CA", pki / "ca-cert.pem", "-CAkey", pki / "ca-key.pem",
                "-set_serial", "0x" + secrets.token_hex(16), "-extfile", extension,
                "-out", directory / "client-cert.pem")
        openssl("verify", "-CAfile", pki / "ca-cert.pem", "-purpose", "sslclient",
                directory / "client-cert.pem")
        database = dict(original, host=address, certificate_sha256=pin,
                        tls_mode="certificate-pin", allow_plaintext=False,
                        credentials_file="mariadb.private.json", timeout_seconds=5)
        (directory / "mariadb.json").write_text(json.dumps(database, indent=2))
        (directory / "settings.json").write_text(json.dumps(node_settings(node), indent=2))
    print("세 노드의 전용 클라이언트 인증서·설정·실행 파일 준비 완료")
    print("CA 개인키는 배포 디렉터리에 포함하지 않았습니다.")
    print("각 노드 파일에는 DB 비밀 파일이 있으므로 디렉터리 내용 전체를 공유하지 마십시오.")


if __name__ == "__main__":
    try:
        main()
    except (RuntimeError, OSError, ValueError, subprocess.SubprocessError) as error:
        print("노드 파일 준비 중단:", error)
        raise SystemExit(1)
