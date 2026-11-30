#!/usr/bin/env python3
"""缓存新鲜度三方对账探针（2026-11-30 新增，变更 #13）。

**为什么需要它**：判「cluster-cache 类的计数差异是活数据还是缺陷」，只看两侧数字不够
—— 两侧都在动，数字永远不等。必须做**三方对账**：

  1. **集群实时真值**：经 k8s-api 代理直取 apiserver 的对象清单（名字集合）；
  2. **两侧缓存的集合差**：陈旧（缓存里有、集群已无）＋ 缺失（集群有、缓存无），两个方向都要算；
  3. **两侧同步时点**：kb_cluster_sync_task 的 full/incremental 结束时间与 cycle 数。

判据：
  · 两侧都「0 陈旧 0 缺失」⇒ 双方缓存都与集群一致（数字差异纯属采样时刻）；
  · 一侧有陈旧 ⇒ 该侧的 watch 丢了 DELETE 事件（**环境**断流，不是实现差）
    —— 前提是两侧**都实现了**「对象消失 ⇒ 删缓存行」（原版 SyncTaskIncrementalSyncResource:330/360，
    复刻 biz/service/cluster_sync.go:833-852）。

用法：
  python3 tools/probe/probe_cache_freshness.py --orig http://127.0.0.1:19080 \
      --mine http://127.0.0.1:19090 --cluster-name prod-home --resource pods \
      --mysql-ct kb-ddl-test-mysql --out /tmp/kb_cache_freshness.json
"""
import argparse
import base64
import json
import subprocess
import sys
import urllib.parse
import urllib.request

CLUSTER_ALIAS = {"<CID>"}


def login(base, user="admin", password="Kuboard123"):
    body = json.dumps({
        "username": user,
        "password": base64.b64encode(password.encode()).decode(),
        "userSource": "dao",
    }).encode()
    req = urllib.request.Request(
        base + "/api/login.kuboard.cn/v4/login", data=body,
        headers={"Content-Type": "application/json"})
    with urllib.request.urlopen(req, timeout=30) as r:
        return json.loads(r.read().decode())["data"]["accessToken"]


def get_json(base, token, path, params=None, timeout=90):
    url = base + path
    if params:
        url += "?" + urllib.parse.urlencode(params)
    req = urllib.request.Request(url, headers={"Authorization": "Bearer " + token})
    with urllib.request.urlopen(req, timeout=timeout) as r:
        return json.loads(r.read().decode())


def find_cluster(base, token, name):
    d = get_json(base, token, "/api/cluster.kuboard.cn/v4/cluster",
                 {"pageNum": 1, "pageSize": 50})
    lst = (d.get("data") or {}).get("list") or []
    for c in lst:
        if (c.get("metadata") or {}).get("name") == name:
            return (c.get("metadata") or {}).get("uid")
    if len(lst) == 1:
        return (lst[0].get("metadata") or {}).get("uid")
    return None


def live_names(base, token, cid, resource, timeout=120):
    """经代理取 apiserver 的实时对象清单（名字集合）。"""
    d = get_json(base, token, "/k8s-api/%s/api/v1/%s" % (cid, resource),
                 timeout=timeout)
    out = set()
    for item in d.get("items") or []:
        md = item.get("metadata") or {}
        out.add((md.get("namespace") or "", md.get("name") or ""))
    return out


def cached_names(mysql_ct, db, cid, resource, timeout=60):
    """读该侧缓存里该资源的 (namespace, name) 集合。"""
    sql = ("SELECT k8s_namespace, k8s_name FROM %s.kb_cluster_sync_data "
           "WHERE cluster_id='%s' AND k8s_api_group='' AND k8s_resource_name='%s'"
           % (db, cid, resource))
    out = subprocess.run(
        ["docker", "exec", mysql_ct, "mysql", "-uroot", "-pkuboard", "-N", "-e", sql],
        capture_output=True, text=True, timeout=timeout)
    rows = []
    for line in out.stdout.strip().split("\n"):
        if not line:
            continue
        parts = line.split("\t")
        if len(parts) >= 2:
            rows.append((parts[0], parts[1]))
    return set(rows)


def sync_marks(mysql_ct, db, cid, resource, timeout=60):
    """取该侧该资源的同步时点与 cycle 数。"""
    sql = ("SELECT full_sync_status, object_count, full_sync_end_time, "
           "incremental_sync_end_time, incremental_sync_cycle_count "
           "FROM %s.kb_cluster_sync_task WHERE cluster_id='%s' "
           "AND k8s_resource_name='%s'" % (db, cid, resource))
    out = subprocess.run(
        ["docker", "exec", mysql_ct, "mysql", "-uroot", "-pkuboard", "-N", "-e", sql],
        capture_output=True, text=True, timeout=timeout)
    for line in out.stdout.strip().split("\n"):
        if line:
            f = line.split("\t")
            return {
                "full_sync_status": f[0] if len(f) > 0 else None,
                "object_count": f[1] if len(f) > 1 else None,
                "full_sync_end_time": f[2] if len(f) > 2 else None,
                "incremental_sync_end_time": f[3] if len(f) > 3 else None,
                "incremental_sync_cycle_count": f[4] if len(f) > 4 else None,
            }
    return None


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--orig", default="http://127.0.0.1:19080")
    ap.add_argument("--mine", default="http://127.0.0.1:19090")
    ap.add_argument("--cluster-name", default="prod-home")
    ap.add_argument("--resource", default="pods", help="核心资源名（空 apiGroup，如 pods）")
    ap.add_argument("--mysql-ct", default="kb-ddl-test-mysql")
    ap.add_argument("--orig-db", default="kuboard_orig")
    ap.add_argument("--mine-db", default="kuboard")
    ap.add_argument("--out", default="/tmp/kb_cache_freshness.json")
    args = ap.parse_args()

    to = login(args.orig)
    tm = login(args.mine)
    co = find_cluster(args.orig, to, args.cluster_name)
    cm = find_cluster(args.mine, tm, args.cluster_name)
    if not co or not cm:
        print("!! 找不到集群（orig=%s mine=%s）" % (co, cm))
        return 1

    live = live_names(args.orig, to, co, args.resource)
    print("集群实时 %s = %d" % (args.resource, len(live)))

    report = {
        "resource": args.resource,
        "cluster": {"orig_uid": co, "mine_uid": cm, "name": args.cluster_name},
        "live_count": len(live),
        "sides": {},
    }
    for label, db, cid in (("orig", args.orig_db, co), ("mine", args.mine_db, cm)):
        cached = cached_names(args.mysql_ct, db, cid, args.resource)
        stale = sorted(cached - live)
        missing = sorted(live - cached)
        side = {
            "cached_count": len(cached),
            "stale_count": len(stale),
            "missing_count": len(missing),
            "stale_sample": stale[:5],
            "missing_sample": missing[:5],
            "sync": sync_marks(args.mysql_ct, db, cid, args.resource),
        }
        report["sides"][label] = side
        print("%-4s 缓存=%-4d 陈旧=%-4d 缺失=%-4d  full=%s incr=%s cycles=%s"
              % (label, side["cached_count"], side["stale_count"], side["missing_count"],
                 (side["sync"] or {}).get("full_sync_end_time"),
                 (side["sync"] or {}).get("incremental_sync_end_time"),
                 (side["sync"] or {}).get("incremental_sync_cycle_count")))

    o, m = report["sides"]["orig"], report["sides"]["mine"]
    if o["stale_count"] == 0 and o["missing_count"] == 0 and \
       m["stale_count"] == 0 and m["missing_count"] == 0:
        report["verdict"] = "两侧缓存都与集群一致 ⇒ 数字差异纯属采样时刻（活数据）"
    else:
        report["verdict"] = "存在陈旧/缺失 ⇒ 结合同步时点判定是 watch 断流丢事件（环境）还是实现差"
    print("结论:", report["verdict"])

    with open(args.out, "w") as f:
        json.dump(report, f, ensure_ascii=False, indent=1)
    print("明细:", args.out)
    return 0


if __name__ == "__main__":
    sys.exit(main())
