import json, sys, urllib.request
sys.path.insert(0, 'tools')
import diff_probe as dp

def get(base, path, tok):
    req = urllib.request.Request(base+path, headers={"Authorization":"Bearer "+tok})
    return json.loads(urllib.request.urlopen(req).read())

tok_o = dp.login("http://127.0.0.1:19080")
tok_m = dp.login("http://127.0.0.1:19090")
for path, name in [("/api/cluster.kuboard.cn/v4/cluster","listClusters"),
                   ("/api/login.kuboard.cn/v4/login-menu","menu"),
                   ("/api/health.kuboard.cn/v4/diagnostics","diagnostics")]:
    a=get("http://127.0.0.1:19080",path,tok_o); b=get("http://127.0.0.1:19090",path,tok_m)
    a=dp.scrub(a); b=dp.scrub(b)
    out=dp.diff(a,b)
    print(f"### {name}: {len(out)} diffs")
    for line in out[:60]: print("  ", line)
