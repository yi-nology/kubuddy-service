import json, base64, urllib.request, urllib.error
def req(url, method='GET', data=None, token=None):
    h = {'Content-Type':'application/json'}
    if token: h['Authorization'] = 'Bearer '+token
    r = urllib.request.Request(url, data=(json.dumps(data).encode() if data is not None else None), headers=h, method=method)
    try:
        with urllib.request.urlopen(r, timeout=30) as resp:
            return resp.status, resp.read().decode('utf8','replace')
    except urllib.error.HTTPError as e:
        return e.code, e.read().decode('utf8','replace')
def login(base):
    s,b = req(base+'/api/login.kuboard.cn/v4/login','POST',{'username':'admin','password':base64.b64encode(b'Kuboard123').decode(),'userSource':'dao'})
    return json.loads(b)['data']['accessToken']
O='http://127.0.0.1:19080'; M='http://127.0.0.1:19090'
to=login(O); tm=login(M)
bodies=[('空对象 {}', {}),
        ('类型不符 {"metadata":"x"}', {'metadata':'x'}),
        ('未知字段 {"__probe__":true}', {'__probe__':True}),
        ('合法 metadata/spec', {'metadata':{'name':'probe-role'},'spec':{}}),
        ('数组体 []', [1,2,3]),
        ('字符串体 "abc"', 'abc'),
       ]
path='/api/auth.kuboard.cn/v4/role'
for label,b in bodies:
    so,bo = req(O+path,'POST',b,to)
    sm,bm = req(M+path,'POST',b,tm)
    def brief(t):
        try:
            d=json.loads(t)
            return ('detail='+str(d.get('detail'))) if 'detail' in d else ('message='+str(d.get('message'))[:90])
        except Exception:
            return t[:60]
    print('%-32s 原版[%s] %s' % (label, so, brief(bo)))
    print('%-32s 复刻[%s] %s' % ('', sm, brief(bm)))