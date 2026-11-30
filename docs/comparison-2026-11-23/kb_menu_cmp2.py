import json, base64, urllib.request, urllib.error
def req(url, method='GET', data=None, token=None):
    h = {'Content-Type':'application/json'}
    if token: h['Authorization'] = 'Bearer '+token
    r = urllib.request.Request(url, data=(json.dumps(data).encode() if data is not None else None), headers=h, method=method)
    try:
        with urllib.request.urlopen(r, timeout=60) as resp:
            return resp.status, resp.read().decode('utf8','replace')
    except urllib.error.HTTPError as e:
        return e.code, e.read().decode('utf8','replace')
def login(base):
    s,b = req(base+'/api/login.kuboard.cn/v4/login','POST',{'username':'admin','password':base64.b64encode(b'Kuboard123').decode(),'userSource':'dao'})
    return json.loads(b)['data']['accessToken']
def paths_of(base, tok):
    s,b = req(base+'/api/login.kuboard.cn/v4/login-menu', token=tok)
    d = json.loads(b)['data']; out=[]
    def walk(nodes, depth):
        for n in nodes or []:
            p = n.get('path') or ''
            if p: out.append(p)
            walk(n.get('children') or n.get('menus'), depth+1)
    walk(d.get('menus'), 0)
    return out
O='http://127.0.0.1:19080'; M='http://127.0.0.1:19090'
to=login(O); tm=login(M)
po=paths_of(O,to); pm=paths_of(M,tm)
so=set(po); sm=set(pm)
print('原版菜单路径 %d / 复刻 %d' % (len(so), len(sm)))
print('仅原版有(%d):' % len(so-sm), sorted(so-sm)[:20])
print('仅复刻有(%d):' % len(sm-so), sorted(sm-so)[:30])
print()
s,b = req(O+'/api/system-config.kuboard.cn/v4/k8s-resources/menu-tree', token=to)
print('原版 menu-tree http=',s,' len=',len(b))
s2,b2 = req(M+'/api/system-config.kuboard.cn/v4/k8s-resources/menu-tree', token=tm)
print('复刻 menu-tree http=',s2,' len=',len(b2))