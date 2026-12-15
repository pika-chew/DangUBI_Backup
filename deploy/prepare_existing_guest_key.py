#!/usr/bin/env python3
"""기존 운영 키를 확인하며 개인키 내용은 출력하지 않습니다."""
import base64
import hashlib
import json
import os
from pathlib import Path
import stat
import subprocess
import sys


def public_key(value):
    parts = value.strip().split()
    if len(parts) < 2 or parts[0] != "ssh-ed25519":
        raise ValueError("기존 키는 ED25519 형식이어야 합니다")
    raw = base64.b64decode(parts[1], validate=True)
    if len(raw) != 51 or raw[:19] != b"\x00\x00\x00\x0bssh-ed25519\x00\x00\x00\x20":
        raise ValueError("공개키 형식 불일치")
    return " ".join(parts[:2])


def command(args):
    environment = {k: v for k, v in os.environ.items() if k not in ("SSH_AUTH_SOCK", "SSH_AGENT_PID")}
    result = subprocess.run(args, text=True, capture_output=True, timeout=40, env=environment)
    if result.returncode:
        raise ValueError("키 대조 또는 기존 키를 사용한 접속 실패: " + args[0])
    return result.stdout


def main():
    os.umask(0o077)
    if os.geteuid() == 0:
        raise ValueError("관리기 사용자로 실행하십시오")
    destination = os.environ["VBM_GUEST_DESTINATION"]
    guest_host = destination.split("@", 1)[1]
    action = sys.argv[1]
    if action == "verify-source":
        if Path.home() != Path(os.environ["VBM_PRIMARY_HOME"]):
            raise ValueError("대표 컨트롤러의 운영 계정에서 실행하십시오")
        key = Path.home() / ".ssh" / "id_ed25519"
        info = key.lstat()
        if not stat.S_ISREG(info.st_mode) or info.st_uid != os.getuid() or info.st_mode & 0o077:
            raise ValueError("원본 개인키 소유자·권한·파일 형식을 확인하십시오")
        derived = public_key(command(["ssh-keygen", "-y", "-P", "", "-f", str(key)]))
        registered = json.loads(command(["openstack", "keypair", "show", os.environ["VBM_KEYPAIR"], "-f", "json", "-c", "public_key"]))
        if derived != public_key(registered["public_key"]):
            raise ValueError("원본 개인키가 OpenStack 운영 키페어와 다릅니다. 배분하지 않습니다")
        host = public_key(command([
            "ssh", "-T", "-oBatchMode=yes", "-oIdentitiesOnly=yes", "-i", str(key),
            "-oStrictHostKeyChecking=yes", "-oConnectTimeout=5", destination,
            "sudo -n cat /etc/ssh/ssh_host_ed25519_key.pub",
        ]))
        fingerprint = base64.b64encode(hashlib.sha256(base64.b64decode(derived.split()[1])).digest()).decode().rstrip("=")
        print(json.dumps({"known_host": guest_host + " " + host + "\n", "fingerprint": "SHA256:" + fingerprint}))
        return
    root = Path.home() / "volume-backup-manager-coordinator"
    if root.is_symlink() or not root.is_dir() or root.stat().st_uid != os.getuid():
        raise ValueError("기존 관리기 디렉터리 불일치")
    directory = root / "ssh"
    created = not directory.exists()
    directory.mkdir(mode=0o700, exist_ok=True)
    info = directory.lstat()
    if not stat.S_ISDIR(info.st_mode) or info.st_uid != os.getuid():
        raise ValueError("SSH 디렉터리 불일치")
    directory.chmod(0o700)
    if action == "directory":
        print(json.dumps({"created": created}))
    elif action == "trust":
        line = sys.stdin.read()
        parts = line.strip().split()
        if len(parts) != 3 or parts[0] != guest_host:
            raise ValueError("호스트키 대상 불일치")
        public_key(" ".join(parts[1:]))
        path = directory / "known_hosts"
        created = not (path.exists() or path.is_symlink())
        if not created:
            info = path.lstat()
            if not stat.S_ISREG(info.st_mode) or info.st_uid != os.getuid() or path.read_text() != line:
                raise ValueError("기존 호스트키가 달라 덮어쓰지 않습니다")
        else:
            with path.open("x", encoding="utf-8") as stream:
                stream.write(line)
        path.chmod(0o600)
        print(json.dumps({"created": created}))
    else:
        raise ValueError("허용되지 않은 작업입니다")


if __name__ == "__main__":
    try:
        main()
    except Exception as error:
        print("기존 SSH 키 준비 실패: " + str(error), file=sys.stderr)
        sys.exit(1)
