import json, sys, urllib.request
sys.path.insert(0, 'tools')
import diff_probe as dp
tok = dp.login("http://127.0.0.1:19080")
def get(path):
    req = urllib.request.Request("http://127.0.0.1:19080"+path, headers={"Authorization":"Bearer "+tok})
    return json.loads(urllib.request.urlopen(req).read())
print("== select-cluster ==")
print(json.dumps(get("/api/cluster.kuboard.cn/v4/cluster-cache/select-cluster"), ensure_ascii=False, indent=1)[:800])
print("== backup warnings ==")
b = get("/api/config.kuboard.cn/v4/backup")
print(json.dumps(b["data"]["metadata"], ensure_ascii=False)[:600])
print("== diagnostics findings ==")
d = get("/api/health.kuboard.cn/v4/diagnostics")
print(json.dumps(d["data"]["findings"], ensure_ascii=False)[:900])
print("== diagnostics cluster[0] keys ==")
print(json.dumps(d["data"]["clusters"][0], ensure_ascii=False)[:600])
