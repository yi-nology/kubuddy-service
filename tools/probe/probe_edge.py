import json, urllib.request, urllib.error, base64, sys

BASE = sys.argv[1] if len(sys.argv)>1 else 'http://127.0.0.1:19080'

def req(method, path, token=None, body=None, extra_hdr=None):
    r = urllib.request.Request(BASE+path, method=method)
    if token: r.add_header('Authorization','Bearer '+token)
    data=None
    if body is not None:
        data=json.dumps(body).encode(); r.add_header('Content-Type','application/json')
    if extra_hdr:
        for k,v in extra_hdr.items(): r.add_header(k,v)
    try:
        resp=urllib.request.urlopen(r, data=data, timeout=10)
        b=resp.read().decode('utf-8','replace'); hdrs=dict(resp.headers); code=resp.status
    except urllib.error.HTTPError as e:
        b=e.read().decode('utf-8','replace'); hdrs=dict(e.headers); code=e.code
    except Exception as e:
        return {'err':str(e)}
    return {'code':code,'hdrs':hdrs,'body':b}

def tok():
    pw=base64.b64encode(b'Kuboard123').decode()
    r=urllib.request.Request(BASE+'/api/login.kuboard.cn/v4/login', method='POST')
    r.add_header('Content-Type','application/json')
    d=json.dumps({"username":"admin","password":pw,"userSource":"dao"}).encode()
    return json.load(urllib.request.urlopen(r,d))['data']['accessToken']

def show(label, r):
    hdrs = r.get('hdrs',{})
    keep = {k:v for k,v in hdrs.items() if k.lower() in ('allow','accept-patch','content-type','www-authenticate','content-length')}
    print(f'{label:60} {r.get("code")} {keep} body={r.get("body","")[:200]!r}')

T=tok()
CASES=[
 # OPTIONS on real routes (anon)
 ('OPTIONS','/api/login.kuboard.cn/v4/login',None,None),
 ('OPTIONS','/api/cluster.kuboard.cn/v4/cluster',None,None),
 ('OPTIONS','/api/login.kuboard.cn/v4/todo',None,None),
 ('OPTIONS','/api/anonymous.kuboard.cn/v4/branding',None,None),
 # OPTIONS with dot unmatched variants (anon)
 ('OPTIONS','/api/zzz.kuboard.cn/v4/x',None,None),
 ('OPTIONS','/a/b.c',None,None),
 ('OPTIONS','/favicon.ico',None,None),
 # unknown methods
 ('TRACE','/nonexistent',None,None),
 ('CONNECT','/nonexistent',None,None),
 ('FOO','/api/login.kuboard.cn/v4/login',None,None),
 ('FOO','/a.b',None,None),
 ('ANY','/api/zzz.kuboard.cn/v4/x',None,None),
 # PATCH anon
 ('PATCH','/nonexistent',None,None),
 ('PATCH','/api/login.kuboard.cn/v4/login',None,None),
 # anon write real routes
 ('POST','/api/cluster.kuboard.cn/v4/cluster',None,{}),
 ('DELETE','/api/login.kuboard.cn/v4/todo/1',None,None),
 ('POST','/api/auth.kuboard.cn/v4/users/1/reset-mfa',None,None),
 ('POST','/api/anonymous.kuboard.cn/v4/oidc/zzz',None,None),
 ('POST','/api/login.kuboard.cn/v4/logout',None,None),
 # k8s-api edges (anon)
 ('GET','/k8s-api/nope/api/v1/pods',None,None),
 ('GET','/k8s-api/nope/a**b',None,None),
 ('GET','/k8s-api/nope',None,None),
 ('GET','/k8s-api/nope/',None,None),
 ('POST','/k8s-api/nope/api/v1/pods',None,{}),
 # writes with dot, auth
 ('POST','/a.b',T,None),
 ('POST','/api/zzz.kuboard.cn/v4/x',T,None),
 ('GET','/api/zzz',None,None),
 ('GET','/api/zzz',T,None),
 ('HEAD','/api/zzz',T,None),
 ('GET','/nonexistent/',None,None),
 ('GET','/nonexistent/',T,None),
]
for m,p,t,b in CASES:
    show(f'{m:7} {p}', req(m,p,token=t,body=b))
# error envelope order check
show('GET /api/cluster.kuboard.cn/v4/cluster (no token)', req('GET','/api/cluster.kuboard.cn/v4/cluster'))
