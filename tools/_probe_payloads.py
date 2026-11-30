#!/usr/bin/env python3
"""Dump exact orig payloads: select-cluster full, listClusters status of 5 clusters,
diagnostics findings full + cluster item full values."""
import base64, json, urllib.request

DEFAULT_PASSWORD = "Kuboard123"
ORIG, REPLICA = 19080, 19090
H = {"X-Supplier-Name":"kuboard-v4","X-Supplier-Version":"v4.3.3.0","X-Supplier-Instance":"0000001",
     "X-Client-Name":"kuboard-v4","X-Client-Version":"v4.3.3.0","X-Client-Instance":"0000001"}
_PB = base64.b64encode(DEFAULT_PASSWORD.encode()).decode()

def login(port):
    req = urllib.request.Request(f"http://127.0.0.1:{port}/api/login.kuboard.cn/v4/login",
        data=json.dumps({"username":"admin","password":_PB,"userSource":"dao"}).encode(),
        headers={"Content-Type":"application/json","Origin":"http://127.0.0.1:19080"})
    return json.loads(urllib.request.urlopen(req, timeout=12).read())["data"]["accessToken"]

def get(port, path, tok):
    h = {"Authorization": f"Bearer {tok}"}
    if port == ORIG: h.update(H)
    req = urllib.request.Request(f"http://127.0.0.1:{port}{path}", headers=h)
    return json.loads(urllib.request.urlopen(req, timeout=30).read())

to, tm = login(ORIG), login(REPLICA)

print("== select-cluster full (orig) ==")
print(json.dumps(get(ORIG, "/api/cluster.kuboard.cn/v4/cluster-cache/select-cluster", to), ensure_ascii=False, indent=1))
print("== select-cluster with auth params (orig) ==")
for q in ["?authScopeType=cluster&authApiGroup=&authResource=pods&authVerb=get",
          "?authScopeType=namespace&authApiGroup=&authResource=pods&authVerb=get",
          "?authScopeType=cluster&authApiGroup=*&authResource=*&authVerb=*"]:
    try:
        j = get(ORIG, "/api/cluster.kuboard.cn/v4/cluster-cache/select-cluster" + q, to)
        print(q, "->", json.dumps(j.get("data"), ensure_ascii=False))
    except Exception as e:
        print(q, "ERR", e)

print("== listClusters status fields (orig) ==")
lo = get(ORIG, "/api/cluster.kuboard.cn/v4/cluster", to)
for it in lo["data"]["list"]:
    md, st = it.get("metadata", {}), it.get("status", {})
    print(json.dumps({"name": md.get("name"), "uid": md.get("uid") or md.get("name"),
        "status": st}, ensure_ascii=False))

print("== diagnostics clusters+findings full (orig) ==")
do = get(ORIG, "/api/health.kuboard.cn/v4/diagnostics", to)
print(json.dumps(do["data"]["clusters"], ensure_ascii=False, indent=1)[:3000])
print("findings:")
print(json.dumps(do["data"]["findings"], ensure_ascii=False, indent=1))
print("== mine diagnostics clusters (values) ==")
dm = get(REPLICA, "/api/health.kuboard.cn/v4/diagnostics", tm)
print(json.dumps(dm["data"]["clusters"], ensure_ascii=False, indent=1)[:1500])
