#!/usr/bin/env python3
"""관리기 전용 SSH 키와 공개키 신뢰를 준비하며 서비스는 제어하지 않습니다."""
import base64
import json
import os
from pathlib import Path
import shlex
import stat
import subprocess
import sys


def public_key(text):
    parts = text.strip().split()
    if len(parts) < 2 or parts[0] != "ssh-ed25519":
        raise ValueError("ED25519 공개키가 아닙니다")
    raw = base64.b64decode(parts[1], validate=True)
    if len(raw) != 51 or raw[:19] != b"\x00\x00\x00\x0bssh-ed25519\x00\x00\x00\x20":
        raise ValueError("공개키 형식이 다릅니다")
    return " ".join(parts[:2])


def checked_file(path):
    info = path.lstat()
    if not stat.S_ISREG(info.st_mode) or info.st_uid != os.getuid():
        raise ValueError("파일 소유자 또는 형식이 다릅니다")


def directory():
    root = Path.home() / "volume-backup-manager-coordinator"
    if root.is_symlink() or not root.is_dir():
        raise ValueError("기존 관리기 디렉터리가 필요합니다")
    path = root / "ssh"
    path.mkdir(mode=0o700, exist_ok=True)
    info = path.lstat()
    if not stat.S_ISDIR(info.st_mode) or info.st_uid != os.getuid():
        raise ValueError("SSH 디렉터리 소유자 또는 형식이 다릅니다")
    path.chmod(0o700)
    return path


def ssh(arguments, data=None):
    env = {k: v for k, v in os.environ.items() if k not in ("SSH_AUTH_SOCK", "SSH_AGENT_PID")}
    result = subprocess.run([
        "ssh", "-T", "-oBatchMode=yes", "-oStrictHostKeyChecking=yes",
        "-oConnectTimeout=5", os.environ["VBM_GUEST_DESTINATION"], *arguments,
    ], input=data, text=True, capture_output=True, timeout=30, env=env)
    if result.returncode:
        raise ValueError("대표 컨트롤러의 기존 검증된 게스트 SSH 접속 실패")
    return result.stdout


GUEST_APPEND = r'''
import base64, fcntl, json, os, pwd, stat, sys
from pathlib import Path
if pwd.getpwuid(os.getuid()).pw_name != "ubuntu":
    raise SystemExit("기존 ubuntu 계정이 필요합니다")
keys = json.load(sys.stdin)
if len(keys) != 3:
    raise SystemExit("노드 목록 불일치")
entries = []
for node, key in sorted(keys.items()):
    parts = key.split()
    if len(parts) != 2 or parts[0] != "ssh-ed25519":
        raise SystemExit("공개키 형식 불일치")
    raw = base64.b64decode(parts[1], validate=True)
    if len(raw) != 51 or raw[:19] != b"\x00\x00\x00\x0bssh-ed25519\x00\x00\x00\x20":
        raise SystemExit("공개키 형식 불일치")
    entries.append('restrict ' + key + ' volume-backup-manager-' + node)
directory = Path.home() / ".ssh"
directory.mkdir(mode=0o700, exist_ok=True)
info = directory.lstat()
if not stat.S_ISDIR(info.st_mode) or info.st_uid != os.getuid():
    raise SystemExit("SSH 디렉터리 불일치")
directory.chmod(0o700)
fd = os.open(directory / "authorized_keys", os.O_RDWR | os.O_APPEND | os.O_CREAT | os.O_NOFOLLOW, 0o600)
with os.fdopen(fd, "r+", encoding="utf-8") as stream:
    fcntl.flock(stream, fcntl.LOCK_EX)
    info = os.fstat(stream.fileno())
    if not stat.S_ISREG(info.st_mode) or info.st_uid != os.getuid():
        raise SystemExit("공개키 파일 불일치")
    current = stream.read()
    existing = current.splitlines()
    additions = []
    for entry in entries:
        comment = entry.split()[-1]
        matching = [line for line in existing if line.split() and line.split()[-1] == comment]
        if matching and matching != [entry]:
            raise SystemExit("동일 이름의 다른 공개키가 있어 중단합니다")
        if not matching:
            additions.append(entry)
    if additions:
        stream.write(("\n" if current and not current.endswith("\n") else "") + "\n".join(additions) + "\n")
        stream.flush()
        os.fsync(stream.fileno())
    os.fchmod(stream.fileno(), 0o600)
print(json.dumps({"added": len(additions)}))
'''


def main():
    nodes = json.loads(os.environ["VBM_NODES"])
    guest_host = os.environ["VBM_GUEST_DESTINATION"].split("@", 1)[1]
    os.umask(0o077)
    if os.geteuid() == 0:
        raise ValueError("root 실행은 허용하지 않습니다")
    action = sys.argv[1]
    path = directory()
    if action == "prepare":
        node = sys.argv[2]
        if node not in nodes:
            raise ValueError("노드 이름 불일치")
        key, pub = path / "id_ed25519", path / "id_ed25519.pub"
        exists = [p.exists() or p.is_symlink() for p in (key, pub)]
        created = False
        if any(exists) and not all(exists):
            raise ValueError("키 쌍이 불완전하여 덮어쓰지 않습니다")
        if not any(exists):
            subprocess.run(["ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-C", "volume-backup-manager-" + node, "-f", str(key)], check=True, capture_output=True)
            created = True
        for file in (key, pub):
            checked_file(file)
            file.chmod(0o600)
        actual = subprocess.check_output(["ssh-keygen", "-y", "-P", "", "-f", str(key)], text=True)
        value = public_key(pub.read_text())
        if public_key(actual) != value:
            raise ValueError("개인키와 공개키 불일치")
        print(json.dumps({"public_key": value, "created": created}))
    elif action == "authorize":
        keys = json.load(sys.stdin)
        if set(keys) != set(nodes):
            raise ValueError("노드 목록 불일치")
        keys = {node: public_key(key) for node, key in keys.items()}
        if len(set(keys.values())) != 3:
            raise ValueError("각 노드의 키가 서로 달라야 합니다")
        hostkey = public_key(ssh(["sudo -n cat /etc/ssh/ssh_host_ed25519_key.pub"]))
        result = json.loads(ssh(["python3 -c " + shlex.quote(GUEST_APPEND)], json.dumps(keys)))
        print(json.dumps({"known_host": guest_host + " " + hostkey + "\n", "added": result["added"]}))
    elif action == "trust":
        line = sys.stdin.read()
        parts = line.strip().split()
        if len(parts) != 3 or parts[0] != guest_host:
            raise ValueError("호스트키 대상 불일치")
        public_key(" ".join(parts[1:]))
        destination = path / "known_hosts"
        created = False
        if destination.exists() or destination.is_symlink():
            checked_file(destination)
            if destination.read_text() != line:
                raise ValueError("기존 전용 호스트키가 달라 덮어쓰지 않습니다")
        else:
            with destination.open("x", encoding="utf-8") as stream:
                stream.write(line)
            created = True
        destination.chmod(0o600)
        print(json.dumps({"created": created}))
    else:
        raise ValueError("허용되지 않은 작업입니다")


if __name__ == "__main__":
    try:
        main()
    except Exception as error:
        print("SSH 준비 실패: " + str(error), file=sys.stderr)
        sys.exit(1)
