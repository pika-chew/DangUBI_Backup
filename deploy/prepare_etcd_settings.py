"""수동 Kolla genconfig용 설정만 준비합니다. 서비스 기동과 전역 설정 변경은 없습니다."""
import os
from pathlib import Path
from site_settings import load_site
import sys


def build_settings(environment, pki):
    required = {"ETCD_NAME", "ETCD_DATA_DIR", "ETCD_CERT_FILE", "ETCD_PEER_CERT_FILE"}
    if not isinstance(environment, dict) or not required.issubset(environment):
        raise RuntimeError("설치된 etcd 기본 환경 구조가 예상과 다릅니다")
    ca = "/var/lib/kolla/share/ca-certificates/backup-manager-etcd-ca.crt"
    certificate = "/etc/etcd/certs/etcd-cert.pem"
    key = "/etc/etcd/certs/etcd-key.pem"
    values = dict(environment)
    values.update({
        "ETCD_TRUSTED_CA_FILE": ca, "ETCD_CLIENT_CERT_AUTH": "true",
        "ETCD_PEER_TRUSTED_CA_FILE": ca, "ETCD_PEER_CLIENT_CERT_AUTH": "true",
        "ETCDCTL_CACERT": ca, "ETCDCTL_CERT": certificate, "ETCDCTL_KEY": key,
    })
    return {
        "enable_etcd": True, "etcd_enable_tls": True, "etcd_protocol": "https",
        "etcd_image_full": "quay.io/openstack.kolla/etcd:2026.2-ubuntu-noble",
        "kolla_certificates_dir": str(pki),
        "kolla_copy_ca_into_containers": True,
        "kolla_copy_backend_tls_files": True,
        "etcd_base_environment": values,
        "etcd_healthcheck_test": ["CMD-SHELL",
            f"healthcheck_curl --cacert {ca} --cert {certificate} --key {key} "
            "https://{{ api_interface_address | put_address_in_context('url') }}:2379/health"],
    }


def main():
    import yaml
    work = Path.home() / "volume-backup-manager-check"
    site = load_site(work)
    pki = work / "etcd-pki"
    output = work / "etcd-deploy.yml"
    if output.exists() or output.is_symlink():
        raise RuntimeError("etcd-deploy.yml이 이미 있습니다. 덮어쓰지 않습니다")
    for relative in ("ca-cert.pem", *(f"{node}/etcd-{kind}.pem"
                      for node in site["vbm_nodes"]
                      for kind in ("cert", "key"))):
        path = pki / relative
        if not path.is_file() or path.is_symlink():
            raise RuntimeError("준비된 인증서·키 파일을 확인하십시오")
    defaults = (Path(sys.prefix) / "share/kolla-ansible/ansible"
                / "roles/etcd/defaults/main.yml")
    original = yaml.safe_load(defaults.read_text())
    settings = build_settings(original.get("etcd_base_environment"), pki)
    ca_dir = pki / "ca"
    if ca_dir.is_symlink():
        raise RuntimeError("CA 배치 디렉터리가 심볼릭 링크입니다")
    ca_dir.mkdir(mode=0o700, exist_ok=True)
    source = (pki / "ca-cert.pem").read_bytes()
    target = ca_dir / "backup-manager-etcd-ca.crt"
    if target.exists() or target.is_symlink():
        if target.is_symlink() or target.read_bytes() != source:
            raise RuntimeError("CA 배치 대상이 기존 인증서와 다릅니다")
    else:
        fd = os.open(target, os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o644)
        with os.fdopen(fd, "wb") as stream:
            stream.write(source)
    fd = os.open(output, os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600)
    with os.fdopen(fd, "w") as stream:
        yaml.safe_dump(settings, stream, allow_unicode=True, sort_keys=False)
    print("etcd-deploy.yml과 CA 복사 원본 준비 완료")
    print("CA 개인키는 배포 대상에 포함하지 않습니다.")
    print("이 설정 파일은 etcd 태그 명령에만 -e @파일로 사용하십시오.")
    print("globals.yml 변경·컨테이너 기동·데이터 볼륨 초기화는 수행하지 않았습니다.")


if __name__ == "__main__":
    try:
        main()
    except (RuntimeError, OSError, ValueError) as error:
        print("설정 준비 중단:", error)
        raise SystemExit(1)
