import json, base64, urllib.request, urllib.error
def req(url, method='GET', data=None, token=None, raw=None):
    h = {'Content-Type':'application/json'}
    if token: h['Authorization'] = 'Bearer '+token
    body = raw if raw is not None else (json.dumps(data).encode() if data is not None else None)
    r = urllib.request.Request(url, data=body, headers=h, method=method)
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
cases=[('POST','/api/auth.kuboard.cn/v4/role'),
       ('POST','/api/auth.kuboard.cn/v4/users'),
       ('POST','/api/login.kuboard.cn/v4/user-key-secret'),
       ('POST','/api/helm.kuboard.cn/v4/chart-repos'),
       ('PUT','/api/cluster.kuboard.cn/v4/cluster/nonexistent-uid'),
       ('POST','/api/mcp.kuboard.cn/v4/change-plans/nonexistent-plan/reject'),
       ('POST','/api/login.kuboard.cn/v4/login-mfa/enroll'),
       ('PUT','/api/auth.kuboard.cn/v4/user-group/nonexistent-uid'),
       ('POST','/api/auth.kuboard.cn/v4/users/prebind-oidc'),
       ('PUT','/api/auth.kuboard.cn/v4/users/nonexistent-uid'),
       ('PUT','/api/auth.kuboard.cn/v4/role/nonexistent-uid'),
       ('PUT','/api/login.kuboard.cn/v4/user-key-secret/nonexistent-uid'),
       ('PUT','/api/login.kuboard.cn/v4/user-key-secret/nonexistent-uid/status'),
       ('POST','/api/login.kuboard.cn/v4/login-update-profile'),
       ('DELETE','/api/login.kuboard.cn/v4/login-mfa/enroll'),
       ('POST','/api/login.kuboard.cn/v4/login-mfa/recovery-codes/regenerate'),
       ]
for meth,path in cases:
    so,bo = req(O+path, meth, {'__probe__': True}, to)
    sm,bm = req(M+path, meth, {'__probe__': True}, tm)
    same = '同' if (so,bo)==(sm,bm) else '★异'
    print('%s %-62s %s' % (same, path, meth))
    if so!=sm or bo!=bm:
        print('    原版[%s] %s' % (so, bo[:220]))
        print('    复刻[%s] %s' % (sm, bm[:220]))