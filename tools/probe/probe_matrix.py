import json, urllib.request, urllib.error, base64

def req(base, method, path, token=None, body=None):
    r = urllib.request.Request(base+path, method=method)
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
    return {'code':code,'allow':hdrs.get('Allow'),'accept_patch':hdrs.get('Accept-Patch','<none>'),'ct':hdrs.get('Content-Type',''),'body':b[:300]}

def token(base):
    pw=base64.b64encode(b'Kuboard123').decode()
    r=urllib.request.Request(base+'/api/login.kuboard.cn/v4/login', method='POST')
    r.add_header('Content-Type','application/json')
    d=json.dumps({"username":"admin","password":pw,"userSource":"dao"}).encode()
    return json.load(urllib.request.urlopen(r,d))['data']['accessToken']

SCEN=[
 ('FOO','/nonexistent',None),('ANY','/api/zzz',None),
 ('GET','/nonexistent',None),('GET','/a.b',None),('GET','/api/zzz.kuboard.cn/v4/x',None),
 ('HEAD','/nonexistent',None),('HEAD','/a.b',None),
 ('OPTIONS','/nonexistent',None),('OPTIONS','/a.b',None),
 ('POST','/nonexistent',None),('PUT','/a.b',None),('DELETE','/nonexistent',None),
 ('POST','/api/login.kuboard.cn/v4/login/zzz',None),
 ('GET','/api/login.kuboard.cn/v4/nonexist',None),
 ('GET','/api/cluster.kuboard.cn/v4/cluster-cache/nope',None),
]
ORIG='http://127.0.0.1:19080'; REPO='http://127.0.0.1:19090'
to=None
for base,label in ((ORIG,'ORIG'),(REPO,'REPL')):
    try: to=token(base)
    except Exception as e: print(label,'token fail',e); continue
    print('='*20,label)
    for m,p,_ in SCEN:
        r=req(base,m,p)
        print(f'{m:8} {p:45} anon -> {r.get("code")} allow={r.get("allow")} ap={r.get("accept_patch")} body={r.get("body","")[:120]!r}')
    for m,p in [('GET','/nonexistent'),('GET','/a.b'),('POST','/nonexistent'),('PUT','/a.b'),('OPTIONS','/nonexistent'),('OPTIONS','/a.b'),('POST','/api/login.kuboard.cn/v4/zzz')]:
        r=req(base,m,p,token=to)
        print(f'{m:8} {p:45} auth -> {r.get("code")} allow={r.get("allow")} ap={r.get("accept_patch")} body={r.get("body","")[:120]!r}')
