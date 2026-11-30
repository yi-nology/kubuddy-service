import json, base64, urllib.request, urllib.error, time
kc = json.load(open('/tmp/ph_kc.json'))
body = {'metadata': {'name': 'k3s-rpi5'}, 'spec': {'importType': 'kubeconfig',
        'importSecretInfo': json.dumps({'certificateAuthorityData': kc['ca'], 'clientCertificateData': kc['cc'], 'clientKeyData': kc['ck']}),
        'apiServerUrl': kc['server'], 'apiServerSkipVerifyHostname': False, 'timeZone': 'Asia/Shanghai'}}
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
for base,label in [('http://127.0.0.1:19080','原版'),('http://127.0.0.1:19090','复刻')]:
    tok = login(base)
    s,b = req(base+'/api/cluster.kuboard.cn/v4/cluster', token=tok)
    d=json.loads(b)['data']; lst=d['list'] if isinstance(d,dict) else d
    uid = lst[0]['metadata']['uid']
    print(label, 'DELETE ->', req(base+'/api/cluster.kuboard.cn/v4/cluster?uid='+uid,'DELETE',{},tok)[0])
    time.sleep(2)
    s,b = req(base+'/api/cluster.kuboard.cn/v4/cluster','POST',body,tok)
    print(label, '同名再导入 ->', s, b[:160])
    time.sleep(1)