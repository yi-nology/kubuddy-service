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
    return {'code':code,'hdrs':hdrs,'body':b}
def tok():
    pw=base64.b64encode(b'Kuboard123').decode()
    r=urllib.request.Request(BASE+'/api/login.kuboard.cn/v4/login', method='POST')
    r.add_header('Content-Type','application/json')
    d=json.dumps({"username":"admin","password":pw,"userSource":"dao"}).encode()
    return json.load(urllib.request.urlopen(r,d))['data']['accessToken']
T=tok()
for m,p,t in [('GET','/cluster/clusters',None),('GET','/foo/bar',None),('GET','/actuator',None),
              ('GET','/actuator/foo',None),('GET','/k8s-ws/zzz',None),('GET','/login',None),
              ('GET','/audit',None),('GET','/helm/a/b',None),('GET','/k8s/a/b',None),('GET','/auth/a/b',None),
              ('GET','/api/login.kuboard.cn/v4/nonexist',T),
              ('PATCH','/api/login.kuboard.cn/v4/todo',T),
              ('DELETE','/api/cluster.kuboard.cn/v4/cluster',T),
              ('POST','/nonexistent/',None),('POST','/nonexistent/',T),
              ('GET','/nonexistent/x/y/z',None)]:
    r=req(m,p,token=t,body={} if m in('POST','PUT','PATCH') else None)
    print(f'{m:7} {p:42} {"auth" if t else "anon"} -> {r.get("code")} body={r.get("body","")[:110]!r}')
print('--- OPTIONS /nonexistent full headers')
r=req('OPTIONS','/nonexistent')
for k,v in sorted(r['hdrs'].items()): print(f'  {k}: {v}')
print('--- GET /nonexistent full headers (anon)')
r=req('GET','/nonexistent')
for k,v in sorted(r['hdrs'].items()): print(f'  {k}: {v}')
