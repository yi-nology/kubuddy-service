#!/usr/bin/env python3
"""Print RAW JSON keys (unnormalized) both sides: listClusters item, menu extraData,
diagnostics item[0]+findings[0], backup keys; and keys the failing tests read."""
import base64, hashlib, json, os, sys, urllib.request
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))


def _admin_password() -> str:
    """管理员口令来源：环境变量优先，其次本机凭据文件（0600）。

    不写字面量：prod 的 admin 已按安全要求轮换掉 DDL 内置口令（2026-12-06 实测
    旧口令 401 / 新口令 200），残留字面量只会让探针以「登录失败」的形式把排障方向带偏。
    """
    env = os.environ.get("KUBUDDY_ADMIN_PASSWORD")
    if env:
        return env
    cred = Path(os.environ.get(
        "KUBUDDY_ADMIN_CREDENTIALS",
        Path.home() / "kuboard" / ".credentials" / "kubuddy-admin-prod-home"))
    if cred.is_file():
        for line in cred.read_text().splitlines():
            if line.startswith("KUBUDDY_ADMIN_PASSWORD="):
                return line.split("=", 1)[1].strip()
    raise SystemExit("缺少 admin 口令：设 KUBUDDY_ADMIN_PASSWORD，或写凭据到 %s" % cred)


ADMIN_PASSWORD = _admin_password()

DB_PASSWORD = ""
for line in Path("/Users/zhangyi/kuboard/kubuddy-service/conf/config.yaml").read_text().splitlines():
    if "password" in line and DB_PASSWORD == "":
        DB_PASSWORD = line.split(":", 1)[1].strip().strip('"')

ORIG_PORT, REPLICA_PORT = 19080, 19090
ORIG_HEADERS = {
    "X-Supplier-Name": "kuboard-v4",
    "X-Supplier-Version": "v4.3.3.0",
    "X-Supplier-Instance": "0000001",
    "X-Client-Name": "kuboard-v4",
    "X-Client-Version": "v4.3.3.0",
    "X-Client-Instance": "0000001",
}
_PASSWORD_B64 = base64.b64encode(ADMIN_PASSWORD.encode()).decode()


def login(base_port):
    req = urllib.request.Request(
        f"http://127.0.0.1:{base_port}/api/login.kuboard.cn/v4/login",
        data=json.dumps({"username": "admin", "password": _PASSWORD_B64, "userSource": "dao"}).encode(),
        headers={"Content-Type": "application/json", "Origin": "http://127.0.0.1:19080"},
    )
    resp = json.loads(urllib.request.urlopen(req, timeout=12).read())
    return resp["data"]["accessToken"]


def fetch(base_port, path, token, extra=None):
    headers = {"Authorization": f"Bearer {token}", "Content-Type": "application/json"}
    if base_port == ORIG_PORT:
        headers.update(ORIG_HEADERS)
    if extra:
        headers.update(extra)
    req = urllib.request.Request(f"http://127.0.0.1:{base_port}{path}", headers=headers)
    return json.loads(urllib.request.urlopen(req, timeout=30).read())


def keys(o, prefix=""):
    out = []
    if isinstance(o, dict):
        for k, v in o.items():
            p = f"{prefix}.{k}" if prefix else k
            out.append(p)
            out.extend(keys(v, p))
    elif isinstance(o, list) and o:
        out.extend(keys(o[0], prefix + "[]"))
    return sorted(set(out))


class Side:
    def __init__(self, port):
        self.port = port
        self.token = login(port)

    def get(self, path, extra=None):
        return fetch(self.port, path, self.token, extra)


def main():
    m, o = Side(REPLICA_PORT), Side(ORIG_PORT)
    # 1. listClusters item keys
    lm = m.get("/api/cluster.kuboard.cn/v4/cluster")
    lo = o.get("/api/cluster.kuboard.cn/v4/cluster")
    def first_item(j):
        d = j.get("data")
        if isinstance(d, list):
            return d[0] if d else {}
        for k in ("items", "records", "list"):
            if isinstance(d, dict) and isinstance(d.get(k), list) and d[k]:
                return d[k][0]
        return d if isinstance(d, dict) else {}
    print("listClusters data keys: mine=%s orig=%s" % (sorted(lm.get("data", {}).keys()) if isinstance(lm.get("data"), dict) else type(lm.get("data")).__name__, sorted(lo.get("data", {}).keys()) if isinstance(lo.get("data"), dict) else type(lo.get("data")).__name__))
    print("listClusters item[0] keys:")
    print("  mine:", sorted(first_item(lm).keys()))
    print("  orig:", sorted(first_item(lo).keys()))
    # 2. diagnostics item[0] + findings keys
    dm = m.get("/api/health.kuboard.cn/v4/diagnostics")
    do = o.get("/api/health.kuboard.cn/v4/diagnostics")
    print("diagnostics cluster item[0] keys:")
    print("  mine:", sorted(dm["data"]["clusters"][0].keys()) if dm["data"].get("clusters") else [])
    print("  orig:", sorted(do["data"]["clusters"][0].keys()) if do["data"].get("clusters") else [])
    print("diagnostics data keys: mine=%s orig=%s" % (sorted(dm["data"].keys()), sorted(do["data"].keys())))
    print("diagnostics findings[0] keys:")
    print("  mine:", keys(dm["data"].get("findings") or [{}]))
    print("  orig:", keys(do["data"].get("findings") or [{}]))
    # 3. backup keys (top + metadata subtree)
    bm = m.get("/api/config.kuboard.cn/v4/backup")
    bo = o.get("/api/config.kuboard.cn/v4/backup")
    print("backup keys:")
    print("  mine:", keys(bm["data"]))
    print("  orig:", keys(bo["data"]))
    print("  warnings mine:", json.dumps(bm["data"]["metadata"].get("warnings"), ensure_ascii=False))
    print("  warnings orig:", json.dumps(bo["data"]["metadata"].get("warnings"), ensure_ascii=False))
    # 4. menu: extraData decode + menuList keys
    mm = m.get("/api/login.kuboard.cn/v4/login-menu")
    mo = o.get("/api/login.kuboard.cn/v4/login-menu")
    for tag, mmx in (("mine", mm), ("orig", mo)):
        ed = mmx["data"]["extraData"].split("::", 1)[0]
        print(f"menu {tag} extraData:", ed[:300])
    try:
        ml_m = m.get("/api/login.kuboard.cn/v4/user/menus?lang=zh_cn")
        ml_o = o.get("/api/login.kuboard.cn/v4/user/menus?lang=zh_cn")
        print("user/menus keys mine:", keys(ml_m.get("data")))
        print("user/menus keys orig:", keys(ml_o.get("data")))
    except Exception as e:
        print("user/menus ERR:", e)
    # 5. select-cluster shape
    for q in ("", "?readyStatusOnly=true"):
        for tag, s in (("mine", m), ("orig", o)):
            try:
                j = s.get("/api/cluster.kuboard.cn/v4/cluster-cache/select-cluster" + q)
                print(f"select-cluster{q} {tag}:", json.dumps(j.get("data"), ensure_ascii=False)[:200])
            except Exception as e:
                print(f"select-cluster{q} {tag} ERR: {e}")


if __name__ == "__main__":
    main()
