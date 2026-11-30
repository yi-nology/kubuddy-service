import json, urllib.request, urllib.error, base64, sys
BASE = sys.argv[1] if len(sys.argv)>1 else 'http://127.0.0.1:19080'
def req(method, path, token=None, body=None):
    r = urllib.request.Request(BASE+path, method=method)
    if token: r.add_header('Authorization','Bearer '+token)
    data=None
    if body is not None:
        data=json.dumps(body).encode(); r.add_header('Content-Type','application/json')
    try:
        resp=urllib.request.urlopen(r, data=data, timeout=10)
        b=resp.read().decode('utf-8','replace'); hdrs=dict(resp.headers); code=resp.status
    except urllib.error.HTTPError as e:
        b=e.read().decode('utf-8','replace'); hdrs=dict(e.headers); code=e.code
    except Exception as e:
        return {'err':str(e)}
    return {'code':code,'allow':hdrs.get('Allow'),'body':b}
def tok():
    pw=base64.b64encode(b'Kuboard123').decode()
    r=urllib.request.Request(BASE+'/api/login.kuboard.cn/v4/login', method='POST')
    r.add_header('Content-Type','application/json')
    d=json.dumps({"username":"admin","password":pw,"userSource":"dao"}).encode()
    return json.load(urllib.request.urlopen(r,d))['data']['accessToken']
T=tok()
CASES=[
 ('PATCH','/api/zzz.kuboard.cn/v4/x',T),
 ('PATCH','/api/zzz',T),
 ('POST','/api/zzz',T),
 ('PUT','/api/zzz',T),
 ('OPTIONS','/k8s-proxy/foo',None),
 ('OPTIONS','/mcp',None),
 ('DELETE','/api/login.kuboard.cn/v4/login',T),
 ('GET','/api/login.kuboard.cn/v4/login/zzz',T),
 ('POST','/api/login.kuboard.cn/v4/login/zzz',T),
 ('GET','/k8s-api/nope/a**b',T),
 ('POST','/k8s-api/nope/api/v1/namespaces/ns/pods',T),
 ('POST','/k8s-api/nope/api/v1/namespaces/ns/pods',None),
 ('GET','/k8s-api/nope/apis/apps/v1/deployments',T),
 ('POST','/api/auth.kuboard.cn/v4/oidc/zzz',None),
 ('POST','/api/anonymous.kuboard.cn/v4/zzz',None),
 ('GET','/api/anonymous.kuboard.cn/v4/zzz',None),
 ('GET','/actuator/health',None),
 ('OPTIONS','/actuator/health',None),
 ('GET','/k8s-ws/probe',None),
]
for m,p,t in CASES:
    r=req(m,p,token=t,body={} if m in('POST','PUT','PATCH') else None)
    print(f'{m:7} {p:50} {"auth" if t else "anon"} -> {r.get("code")} allow={r.get("allow")} body={r.get("body","")[:180]!r}')
