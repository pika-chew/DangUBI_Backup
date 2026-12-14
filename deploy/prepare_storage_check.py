"""클라이언트 인증서와 전용 운영 검증 설정을 준비합니다. 네트워크/DB 쓰기는 없습니다."""
import json
import os
from pathlib import Path
import secrets
import subprocess

PINS = {
    "10.10.0.11": "2119f087f5c303b6433e5fc8c3d4b1de98d4f6267f64d46e031a5a16ee8fb610",
    "10.10.0.12": "81ed463096735d4b7108b3d810ee7959e4f4dfe9f595385c85b46988dc940951",
    "10.10.0.13": "71ffaf658fac36558c0221fb56c47765e06e00d465489d24b58638a32fc2e1e4",
}


def main():
    os.umask(0o077)
    work = Path.home() / "volume-backup-manager-check"
    directory = work / "storage-validation"
    if directory.exists() or directory.is_symlink():
        raise RuntimeError("storage-validation이 이미 있습니다. 덮어쓰지 않습니다")
    pki = work / "etcd-pki"
    for name in ("ca-cert.pem", "ca-key.pem"):
        if not (pki / name).is_file() or (pki / name).is_symlink():
            raise RuntimeError("서명에 필요한 CA 파일을 확인하십시오")
    original = json.loads((work / "mariadb.os-ctl1.pin.json").read_text())
    if original.get("tls_mode") != "certificate-pin" or original.get("host") != "10.10.0.11":
        raise RuntimeError("기존 직접 접속 설정을 확인하십시오")
    secret = Path(original["credentials_file"])
    if not secret.is_absolute():
        secret = work / secret
    if not secret.is_file():
        raise RuntimeError("기존 DB 비밀 파일이 없습니다")
    directory.mkdir(mode=0o700)
    def openssl(*args):
        subprocess.run(["openssl", *map(str, args)], check=True, timeout=30)
    key = directory / "client-key.pem"
    certificate = directory / "client-cert.pem"
    request = directory / "client.csr"
    extension = directory / "client-ext.cnf"
    extension.write_text("basicConstraints=critical,CA:FALSE\nkeyUsage=critical,digitalSignature\nextendedKeyUsage=clientAuth\n")
    openssl("genrsa", "-out", key, "3072")
    openssl("req", "-new", "-key", key, "-out", request,
            "-subj", "/CN=backup-manager-storage-validation")
    openssl("x509", "-req", "-sha256", "-days", "365", "-in", request,
            "-CA", pki / "ca-cert.pem", "-CAkey", pki / "ca-key.pem",
            "-set_serial", "0x" + secrets.token_hex(16), "-extfile", extension,
            "-out", certificate)
    openssl("verify", "-CAfile", pki / "ca-cert.pem", "-purpose", "sslclient", certificate)
    databases = []
    for number, (host, pin) in enumerate(PINS.items(), 1):
        values = dict(original, host=host, certificate_sha256=pin,
                      credentials_file=str(secret), allow_plaintext=False)
        name = f"database-{number}.json"
        (directory / name).write_text(json.dumps(values, indent=2))
        databases.append(name)
    settings = {"endpoints": [f"https://{host}:2379" for host in PINS],
                "ca_file": str(pki / "ca-cert.pem"),
                "certificate_file": "client-cert.pem", "key_file": "client-key.pem",
                "database_settings": databases}
    (directory / "settings.json").write_text(json.dumps(settings, indent=2))
    print("전용 클라이언트 인증서와 검증 설정 준비 완료. CA 개인키는 복사하지 않았습니다.")


if __name__ == "__main__":
    try:
        main()
    except (RuntimeError, OSError, ValueError, subprocess.SubprocessError) as error:
        print("설정 준비 중단:", error)
        raise SystemExit(1)
