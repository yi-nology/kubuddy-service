import json, sys, urllib.request
sys.path.insert(0, 'tools')
import diff_probe as dp
tok = dp.login("http://127.0.0.1:19080")
def get(path):
    req = urllib.request.Request("http://127.0.0.1:19080"+path, headers={"Authorization":"Bearer "+tok})
    return json.loads(urllib.request.urlopen(req).read())
d = get("/api/health.kuboard.cn/v4/diagnostics")
print("== all findings ==")
print(json.dumps(d["data"]["findings"], ensure_ascii=False, indent=0))
print("== listClusters k8sVersion[0] ==")
c = get("/api/cluster.kuboard.cn/v4/cluster")
print(json.dumps(c["data"]["list"][0]["status"], ensure_ascii=False))
