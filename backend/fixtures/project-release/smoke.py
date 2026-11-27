"""Executable contract tests. Results explicitly distinguish simulations."""
import base64
import hashlib
import http.client
import http.cookiejar
import json
from pathlib import Path
import sys
import time
import urllib.error
import urllib.request
import uuid

TOKEN=Path('/run/secrets/lab-token').read_text().strip()
COMMIT='1111111111111111111111111111111111111111'
CHECKS=[]

def call(host,path,value=None,expected=200,headers=None,raw=False,opener=None):
    data=None if value is None else json.dumps(value).encode()
    req=urllib.request.Request('http://'+host+':8080'+path,data=data,headers={'Authorization':'Bearer '+TOKEN,'Content-Type':'application/json',**(headers or {})})
    try:
        response=(opener.open if opener else urllib.request.urlopen)(req,timeout=10)
    except urllib.error.HTTPError as err:
        response=err
    with response:
        body=response.read();code=response.status;meta=dict(response.headers)
    assert code==expected,(host,path,code,expected)
    return (body if raw else (json.loads(body) if body else {})),meta

def wait(host):
    deadline=time.monotonic()+90
    while True:
        try: return call(host,'/health')[0]
        except (OSError,urllib.error.URLError,AssertionError):
            if time.monotonic()>deadline: raise
            time.sleep(1)

def record(name): CHECKS.append(name)
def command(host,resource,action,rev,version='',project='pdr-tests',binding='',request=None):
    return {'requestId':request or str(uuid.uuid4()),'project':project,'resource':resource,'action':action,'version':version,'expectedRevision':rev,'binding':binding}
def fault(host,resource,mode):call(host,'/api/faults',{'resource':resource,'mode':mode})

def persistence(create):
    wait('windows')
    request=str(uuid.uuid5(uuid.NAMESPACE_URL,'pdr-lab/persistent-resource'))
    if create:call('windows','/api/commands',command('windows','scm/pdr-persist','deploy',0,'v1',request=request))
    result,_=call('windows','/api/requests/'+request)
    assert result['result']['resource']['version']=='v1'
    state,_=call('windows','/api/state')
    assert state['resources']['scm/pdr-persist']['revision']==1
    record('persistent-receipt-and-resource')

if '--persistence-only' in sys.argv:
    persistence(False)
    print(json.dumps({'passed':CHECKS,'scope':'simulation-persistence-after-container-restart'}));sys.exit(0)

for host in ['windows','linux','github','jenkins']:
    health=wait(host)
    assert health['simulated'] is True and health['runtimeOS']=='linux' and health['scope']=='simulation-only'
    call(host,'/api/state',expected=401,headers={'Authorization':'Bearer invalid'})
record('simulation-labels-and-authentication')

for host,runtime in [('python-app','python'),('node-app','nodejs'),('go-app','go')]:
    info=wait(host)
    assert info['runtime']==runtime and info['version']=='v1' and info['scope']=='container-sample'
    record('real-linux-'+runtime+'-process')

suffix=uuid.uuid4().hex[:8]
for host,kind in [('windows','scm'),('windows','iis'),('linux','systemd'),('linux','compose')]:
    resource=kind+'/app-'+suffix
    binding='app-'+suffix+'.test:8080' if kind=='iis' else ''
    original=command(host,resource,'deploy',0,'v1',binding=binding)
    first,_=call(host,'/api/commands',original);assert first['status']=='succeeded'
    replay,_=call(host,'/api/commands',original);assert replay['replayed'] and replay['resource']['revision']==1
    call(host,'/api/commands',{**original,'version':'v2'},expected=409)
    call(host,'/api/commands',command(host,resource,'stop',0),expected=409)
    call(host,'/api/commands',command(host,resource,'stop',1,project='other-project'),expected=403)
    fault(host,resource,'file-locked')
    failed,_=call(host,'/api/commands',command(host,resource,'deploy',1,'v2',binding=binding));assert failed['status']=='failed' and failed['resource']['version']=='v1'
    fault(host,resource,'permission-denied')
    failed,_=call(host,'/api/commands',command(host,resource,'stop',1));assert failed['code']=='permission-denied' and failed['resource']['revision']==1
    fault(host,resource,'timeout-before')
    failed,_=call(host,'/api/commands',command(host,resource,'stop',1));assert failed['code']=='timeout-before'
    fault(host,resource,'health-failed')
    failed,_=call(host,'/api/commands',command(host,resource,'deploy',1,'v2',binding=binding));assert failed['rolledBack'] and failed['resource']['version']=='v1'
    call(host,'/api/commands',command(host,resource,'deploy',1,'v2',binding=binding))
    restored,_=call(host,'/api/commands',command(host,resource,'rollback',2));assert restored['resource']['version']=='v1'
    fault(host,resource,'response-lost')
    uncertain=command(host,resource,'deploy',3,'v3',binding=binding)
    try:
        call(host,'/api/commands',uncertain)
        raise AssertionError('response loss was not injected')
    except (http.client.RemoteDisconnected,ConnectionResetError,urllib.error.URLError):pass
    receipt,_=call(host,'/api/requests/'+uncertain['requestId']);assert receipt['result']['resource']['version']=='v3'
    replay,_=call(host,'/api/commands',uncertain);assert replay['replayed'] and replay['resource']['revision']==4
    if kind=='iis':
        call(host,'/api/commands',command(host,'iis/conflict-'+suffix,'deploy',0,'v1',binding=binding),expected=409)
    call(host,'/api/commands',command(host,resource,'delete',4),expected=409)
    call(host,'/api/commands',command(host,resource,'stop',4))
    call(host,'/api/commands',command(host,resource,'delete',5))
    record('simulated-'+kind+'-lifecycle-failures-ownership-and-idempotency')

commit,_=call('github','/repos/pdr/sample/commits/main');assert commit['sha']==COMMIT
artifact,_=call('github','/repos/pdr/sample/zipball/'+COMMIT,raw=True)
sha=hashlib.sha256(artifact).hexdigest()
crumb,_=call('jenkins','/crumbIssuer/api/json')
_,meta=call('jenkins','/job/pdr-sample/build',{},expected=201,headers={crumb['crumbRequestField']:crumb['crumb']})
queue=meta['Location'].removeprefix('http://jenkins:8080')
item,_=call('jenkins',queue+'api/json');number=item['executable']['number']
result,_=call('jenkins',f'/job/pdr-sample/{number}/api/json');assert result['result']=='SUCCESS'
built,_=call('jenkins',f'/job/pdr-sample/{number}/artifact/app.zip',raw=True);assert hashlib.sha256(built).hexdigest()==sha
record('simulated-github-and-jenkins-fixed-artifact')

# Real Jenkins: password + session-bound CSRF crumb; no plugin installation.
jar=http.cookiejar.CookieJar();opener=urllib.request.build_opener(urllib.request.HTTPCookieProcessor(jar))
auth={'Authorization':'Basic '+base64.b64encode(('pdr-lab:'+TOKEN).encode()).decode()}
deadline=time.monotonic()+120
while True:
    try: realcrumb,_=call('jenkins-real','/crumbIssuer/api/json',headers=auth,opener=opener);break
    except (OSError,urllib.error.URLError,AssertionError):
        if time.monotonic()>deadline:raise
        time.sleep(2)
_,meta=call('jenkins-real','/job/pdr-sample/build',{},expected=201,headers={**auth,realcrumb['crumbRequestField']:realcrumb['crumb']},opener=opener)
location=meta['Location'];assert location.startswith('http://jenkins-real:8080/queue/item/')
queue=location.removeprefix('http://jenkins-real:8080')
while True:
    item,_=call('jenkins-real',queue+'api/json',headers=auth,opener=opener)
    if 'executable' in item:break
    assert time.monotonic()<deadline,'Jenkins build never started';time.sleep(1)
number=item['executable']['number']
while True:
    result,_=call('jenkins-real',f'/job/pdr-sample/{number}/api/json',headers=auth,opener=opener)
    if not result['building']:break
    assert time.monotonic()<deadline,'Jenkins build did not finish';time.sleep(1)
assert result['result']=='SUCCESS',('Jenkins build failed',number,result['result'])
built,_=call('jenkins-real',f'/job/pdr-sample/{number}/artifact/app.zip',headers=auth,raw=True,opener=opener)
assert hashlib.sha256(built).hexdigest()==sha
record('real-jenkins-build-and-artifact-from-simulated-github')
persistence(True)
print(json.dumps({'passed':CHECKS,'artifactSHA256':sha,'jenkinsBuild':number,'scope':'docker-lab-not-production-release-acceptance'},sort_keys=True))
