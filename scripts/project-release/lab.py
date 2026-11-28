"""Manage only the isolated nt-pdr-phase1-lab Compose project."""
import argparse
from datetime import datetime, timezone
import json
import os
from pathlib import Path
import secrets
import subprocess
import sys
import urllib.request

REPO=Path(__file__).resolve().parents[2]
FIXTURE=REPO/'backend/fixtures/project-release'
LOCAL=REPO/'.local/pdr/phase1-lab'
GO_IMAGE='public.ecr.aws/docker/library/golang:1.27.3-alpine@sha256:fa3d596898d9f126af7c01d14ee7597bab3f39cccf392ef36b69fe77cd681f18'
PROJECT='nt-pdr-phase1-lab'

def run(args,capture=False):
    env=os.environ.copy();env['PDR_LAB_ROOT']=str(LOCAL)
    return subprocess.run(args,cwd=REPO,env=env,check=True,text=True,encoding="utf-8",stdout=subprocess.PIPE if capture else None).stdout

def compose(*args,capture=False):
    return run(['docker','compose','--project-name',PROJECT,'--file',str(FIXTURE/'compose.yaml'),*args],capture)

def prepare():
    for p in [REPO/'.local',REPO/'.local/pdr',LOCAL]:
        if p.is_symlink() or (hasattr(p,'is_junction') and p.is_junction()):raise RuntimeError('Refusing lab path through link')
        p.mkdir(exist_ok=True)
    LOCAL.chmod(0o700)
    token=LOCAL/'lab-token'
    if token.is_symlink():raise RuntimeError('Refusing token link')
    if not token.exists():
        fd=os.open(token,os.O_WRONLY|os.O_CREAT|os.O_EXCL,0o600)
        with os.fdopen(fd,'w') as f:f.write(secrets.token_hex(32))
    if len(token.read_text().strip())!=64:raise RuntimeError('Invalid lab token; do not rotate while volumes exist')
    out=LOCAL/'bin';out.mkdir(exist_ok=True)
    run(['docker','run','--rm','--network','none','-v',str(FIXTURE/'samples')+':/src:ro','-v',str(out)+':/out','-w','/src','-e','CGO_ENABLED=0','-e','GOOS=linux','-e','GOARCH=amd64','-e','GO111MODULE=off',GO_IMAGE,'go','build','-o','/out/sample-go','go_app.go'])

def status(display=True):
    text=compose('ps','--format','json',capture=True).strip()
    rows=json.loads(text) if text.startswith('[') else [json.loads(x) for x in text.splitlines() if x]
    result={}
    for row in rows:
        ports=[{'host':p['URL'],'port':p['PublishedPort'],'target':p['TargetPort']} for p in row.get('Publishers') or [] if p.get('PublishedPort')]
        result[row['Service']]={'state':row.get('State'),'health':row.get('Health'),'ports':ports}
    names={8080:'jenkins-real',8081:'github',8082:'windows',8083:'linux',8084:'jenkins-simulator',8085:'python-app',8086:'node-app',8087:'go-app',5432:'postgres'}
    endpoints={}
    for port in result.get('gateway',{}).get('ports',[]):
        if port['target'] in names:
            prefix='postgresql' if port['target']==5432 else 'http'
            endpoints[names[port['target']]]=f"{prefix}://127.0.0.1:{port['port']}"
    result['endpoints']=endpoints
    if LOCAL.exists(): (LOCAL/'endpoints.json').write_text(json.dumps(result,indent=2),encoding='utf-8')
    if display: print(json.dumps(result,indent=2))
    return result

def check():
    report={'startedAt':datetime.now(timezone.utc).isoformat(),'status':'running',
            'scope':'docker-lab-not-production-release-acceptance'}
    target=LOCAL/'verification.json'
    if not LOCAL.is_dir():raise RuntimeError('Run up before check')
    target.write_text(json.dumps(report,indent=2),encoding='utf-8')
    try:
        report['contracts']=json.loads(compose('run','--rm','--no-deps','verify',capture=True))
        compose('restart','windows')
        report['restart']=json.loads(compose('run','--rm','--no-deps','verify','python','-B','/fixtures/smoke.py','--persistence-only',capture=True))
        current=status(display=False)
        for service in current.values():
            for port in service.get('ports',[]):
                if port['host']!='127.0.0.1':raise RuntimeError('Unexpected non-loopback lab port')
        expected={'github','windows','linux','jenkins-simulator','python-app','node-app','go-app','jenkins-real','postgres'}
        if set(current['endpoints'])!=expected:raise RuntimeError('Missing lab endpoints')
        report['hostChecks']=[]
        for name,url in current['endpoints'].items():
            if name=='postgres':continue
            path='/login' if name=='jenkins-real' else '/health'
            with urllib.request.urlopen(url+path,timeout=10) as response:
                if response.status!=200:raise RuntimeError('Host endpoint unavailable: '+name)
                response.read()
            report['hostChecks'].append(name)
        query=compose('exec','-T','postgres','psql','-U','pdr_lab','-d','pdr_lab','-Atc','SELECT current_database()',capture=True).strip()
        if query!='pdr_lab':raise RuntimeError('Unexpected lab database')
        report['hostChecks'].append('postgres-internal-sql')
        report['endpoints']=current['endpoints']
        report['status']='passed'
    except Exception:
        report['status']='failed'
        raise
    finally:
        report['finishedAt']=datetime.now(timezone.utc).isoformat()
        target.write_text(json.dumps(report,indent=2),encoding='utf-8')
        print(json.dumps(report,indent=2))

def main():
    parser=argparse.ArgumentParser(description=__doc__)
    parser.add_argument('action',choices=['up','check','status','down'])
    parser.add_argument('--volumes',action='store_true',help='With down only: delete this lab project volumes')
    args=parser.parse_args()
    if args.volumes and args.action!='down':parser.error('--volumes is only valid with down')
    if args.action=='up':
        if run(['docker','info','--format','{{.OSType}}'],True).strip()!='linux':raise RuntimeError('This simulation stack requires Linux containers')
        prepare();compose('up','--detach','--wait','--wait-timeout','180');status()
    elif args.action=='check':
        check()
    elif args.action=='status':status()
    else:compose('down',*(['--volumes'] if args.volumes else []))

if __name__=='__main__':
    try:main()
    except (subprocess.CalledProcessError,RuntimeError) as err:
        print(str(err),file=sys.stderr);sys.exit(1)
