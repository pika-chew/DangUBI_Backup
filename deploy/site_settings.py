"""운영 배포 위치와 식별자를 Git 밖에서 읽습니다."""
import ipaddress
import json
import re
import stat


def load_site(work):
    path = work / "site.private.json"
    mode = path.lstat().st_mode
    if not stat.S_ISREG(mode) or mode & 0o077:
        raise RuntimeError("site.private.json은 권한 0600의 일반 파일이어야 합니다")
    try:
        site = json.loads(path.read_text(encoding="utf-8"))
        nodes = site["vbm_nodes"]
        if not isinstance(nodes, dict) or len(nodes) != 3 or site["vbm_primary"] not in nodes:
            raise ValueError
        addresses = set()
        for name, node in nodes.items():
            if not re.fullmatch(r"[A-Za-z0-9][A-Za-z0-9_.-]*", name):
                raise ValueError
            addresses.add(ipaddress.IPv4Address(node["address"]))
            if not re.fullmatch(r"[0-9a-fA-F]{64}", node["db_pin"]):
                raise ValueError
        if len(addresses) != 3:
            raise ValueError
        ipaddress.IPv4Address(site["vbm_db_vip"])
    except (KeyError, TypeError, ValueError) as error:
        raise RuntimeError("비공개 배포 설정의 노드·주소·지문을 확인하십시오") from error
    return site
