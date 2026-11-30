"""Run in an isolated Linux container: python3 tests/upgrade_test.py (no Docker socket)."""
import io
import json
import os
from pathlib import Path
import subprocess
import tempfile
import unittest

SCRIPT = Path(__file__).resolve().parents[1] / 'scripts/upgrade.sh'
SHIM = r"""#!/usr/bin/env python3
import io,json,os,sys,tarfile
from pathlib import Path
a=sys.argv[1:]; name=Path(sys.argv[0]).name
with open(os.environ['CALLS'],'a') as f: f.write(name+' '+json.dumps(a)+'\n')
mode=os.environ.get('CASE','')
if name=='docker' and a==['compose','up','--help']:
 print('--wait-timeout SECONDS' if mode!='legacy-compose' else 'Usage: docker compose up'); sys.exit(0)
if name=='docker' and a and a[0]=='compose':
 for i,v in enumerate(a):
  if v in ('config','ps','exec','up','stop'):
   name='puppeteerctl';a=a[i:];break
if name=='curl':
 release=os.environ.get('RELEASE','r17-rc11')
 m={'product':'Puppeteer','version':release,'platform':'linux/amd64','schemaVersion':110 if (release == 'r17-rc13' or release.startswith('beta')) else 107,'images':[{'component':c,'pinnedReference':'cloners/puppeteer-'+c+'@sha256:'+'a'*64} for c in (['server','web','graphics','renderer'] if (release == 'r17-rc13' or release.startswith('beta')) else ['server','web'])]}
 if mode=='identity': m['schemaVersion']=110
 if mode=='same-schema': m['schemaVersion']=165
 if mode=='invalid': m['images'][0]['pinnedReference']='evil/image:latest'
 Path(a[a.index('-o')+1]).write_text(json.dumps(m))
elif name=='docker':
 if a[:2]==['image','inspect']: print(json.dumps({'io.puppeteer.database.budget':'v1'}))
 if a[0]=='create': print('c'*64)
 if a[0]=='cp':
  if '/app/deployment/.' in a[1]:
   target=Path(a[-1]);target.mkdir(exist_ok=True)
   (target/'enroll-deployd.sh').write_text('#!/bin/bash\ntouch "$1/auto-enrolled"\n')
  elif '/app/deployment/enroll-deployd.py' in a[1]:
   Path(a[-1]).write_bytes(Path(os.environ['ENROLL_HELPER']).read_bytes())
  else: Path(a[-1]).write_text('#!/bin/sh\nexit 0\n')
 if a[0]=='pull' and mode=='pull-failure': sys.exit(1)
 if a[0]=='inspect':
  print(('cloners/puppeteer-'+('server' if a[-1]=='a'*64 else 'web')+'@sha256:'+'a'*64) if '{{.Config.Image}}' in a else 'sha256:'+'b'*64)
 if a[0]=='run':
  with tarfile.open(fileobj=sys.stdout.buffer,mode='w|') as t:
   data=b'preserved'; entry=tarfile.TarInfo('storage/file'); entry.size=len(data); t.addfile(entry,io.BytesIO(data))
elif name=='puppeteerctl':
 if '/app/puppeteer-deployd' in a and 'test' in a: sys.exit(0 if mode=='auto-enroll' else 1)
 if a[:2]==['ps','--status']: print('postgres\nserver\nweb\nguacd')
 elif a[:2]==['ps','-q']: print(('a' if a[-1]=='server' else 'b')*64)
 elif a[:3]==['config','--format','json']:
  env={'NT_RUNTIME_PROFILE':'/var/lib/retired-product/runtime/active.json'};ports=[]
  if mode=='existing-proxy':
   ports=[{'target':13306,'published':'23306','host_ip':'127.0.0.1','protocol':'tcp'}]
  if mode=='custom-listener':env['NT_DATABASE_PROXY_ADDR']='127.0.0.1:13306'
  managed=Path(os.environ['DEPLOY'])/'database-proxy-managed.yaml'
  if managed.exists():
   content=json.loads(managed.read_text())['services']['server'];env.update(content.get('environment',{}));ports+=content.get('ports',[])
  print(json.dumps({'name':'puppeteer','services':{'server':{'environment':env,'ports':ports,'volumes':[{'type':'volume','source':'appdata','target':'/var/lib/retired-product'}]}}}))
 elif a[:2]==['config','--images']: print('old-server\nold-web')
 elif a[:3]==['exec','-T','postgres']:
  if any('SELECT schema_version' in v for v in a): print({'downgrade':'108','same-schema':'165'}.get(mode,'106'))
  elif any('pg_dump' in v for v in a):
   if mode=='backup-failure': sys.exit(1)
   print('fixture dump')
  else: print('fixture contents')
 elif a[0]=='up' and mode=='start-failure': sys.exit(1)
"""

@unittest.skipUnless(os.name=='posix' and os.geteuid()==0, 'isolated Linux root container required')
class Upgrade(unittest.TestCase):
 def test_product_identity_path_upgrade(self):
  self.run_case(case='identity')
 def test_automatic_adoption(self):
  self.run_case(case="auto-enroll")

 def test_managed_deployment_upgrade(self):
  self.run_case(managed=True)

 def test_published_upgrade_with_managed_database_budget(self):
  self.run_case(managed=True,published=True,budget=True)

 def test_beta014_to_beta015_keeps_schema_and_replaces_executor(self):
  self.run_case(case='same-schema',managed=True,published=True,version='beta0.15')

 def test_incompatible_compose_fails_before_downtime(self):
  self.run_case(case='legacy-compose')

 def test_completed_admin_cancellation_permits_manual_preflight(self):
  terminal={'format':1,'stage':'failed','reason':'管理员在任务启动前取消','planDigest':'a'*64,
            'plan':{'id':'b'*32},'events':[{'stage':'queued'},{'stage':'failed'}],
            'started':'2026-11-30T04:00:00Z','updated':'2026-11-30T04:01:00Z'}
  self.run_case(check=True,published=True,upgrade_stage=terminal)

 def test_upgrade_adopts_graphics(self):
  self.run_case(managed=True,graphics='enabled')

 def test_upgrade_preserves_disabled_graphics(self):
  self.run_case(managed=True,graphics='disabled')

 def test_published_components_preserve_disabled_state(self):
  self.run_case(managed=True,graphics='disabled',published=True)

 def test_published_release_preflight(self):
  self.run_case(check=True,published=True)

 def test_historical_four_component_release_preflight(self):
  self.run_case(check=True,published=True,version='r17-rc13')

 def test_invalid_version_rejected_before_deployment_access(self):
  for version in ['latest','beta01.9','beta0.09','beta0.9/../x','beta0.9;id','r17-rc0','beta0.9\n']:
   result=subprocess.run(['bash',str(SCRIPT),'--version',version],stdout=subprocess.PIPE,stderr=subprocess.PIPE,universal_newlines=True)
   self.assertNotEqual(result.returncode,0)
   self.assertIn('Version must be an explicit',result.stderr)

 def run_case(self, case='', check=False, proxy=False, repeat=False, managed=False, graphics=None, published=False, version=None, upgrade_stage=None, budget=False):
  with tempfile.TemporaryDirectory() as td:
   root=Path(td); deploy=root/'deploy'; config=deploy/'config'; config.mkdir(parents=True)
   original='PUPPETEER_SERVER_IMAGE=old-server\nPUPPETEER_WEB_IMAGE=old-web\nPUPPETEER_ORIGIN=https://custom.example\nPUPPETEER_GRAPHICS_IMAGE=custom-graphics\n'
   if published: original=original.replace('custom-graphics','cloners/puppeteer-graphics:r17-rc1')+'PUPPETEER_RENDERER_IMAGE=cloners/puppeteer-renderer:r17-rc1\n'
   (config/'production.env').write_text(original)
   (config/'private-key').write_text('must-not-change')
   (deploy/'compose.yaml').write_text('custom compose must remain')
   binaries=root/'bin'; binaries.mkdir()
   for target in [binaries/'docker',binaries/'curl',binaries/'systemctl']:
    target.write_text(SHIM);target.chmod(0o700)
   (deploy/'puppeteerctl').write_text('#!/usr/bin/env bash\nset -euo pipefail\nexec docker compose --env-file '+str(config/'production.env')+' -p puppeteer -f '+str(deploy/'compose.yaml')+' -f '+str(deploy/'custom.yaml')+' "$@"\n')
   (deploy/'puppeteerctl').chmod(0o700)
   if upgrade_stage is not None:
    state=config/'upgrade-state';state.mkdir()
    journal=upgrade_stage if isinstance(upgrade_stage,dict) else {'format':1,'stage':upgrade_stage}
    (state/'upgrade.json').write_text('corrupted' if upgrade_stage=='corrupt' else json.dumps(journal,ensure_ascii=False),encoding='utf-8')
   if managed:
    if case=='same-schema': (deploy/'installed-version').write_text('beta0.14\n')
    (config/'deployment-progress.conf').write_text('# prior progress route\n')
    (config/'deployd.json').write_text(json.dumps({'executor':{'Project':'puppeteer'}}))
    model={'services':{'server':{'image':'old-server','environment':{'KEEP':'secret'}},'web':{'image':'old-web'}}}
    if budget: model['x-puppeteer-database-budget']=1
    (deploy/'compose-managed.json').write_text(json.dumps(model))
   if graphics:
    model=json.loads((deploy/'compose-managed.json').read_text())
    model['networks']={'graphics':{'internal':True}}
    model['services']['server']['networks']={'graphics':None}
    model['services']['server']['environment'].update({'NT_GUACD_ADDR':'guacd:4822','NT_GUACD_RELAY_HOST':'server','NT_RDP_DRIVE_ENABLED':'true'})
    model['services']['guacd']={'image':'custom-graphics:1','networks':{'graphics':None},'healthcheck':{'test':['CMD','health']},'volumes':['preserved:/storage']}
    if graphics=='disabled':
     model['x-puppeteer-graphics']={'version':1,'driveEnabled':'true'}
     model['services']['guacd'].update({'profiles':['puppeteer-graphics-disabled'],'labels':{'io.puppeteer.managed.graphics':'v1'}})
     model['services']['server']['environment'].update({'NT_GUACD_ADDR':'','NT_GUACD_RELAY_HOST':'','NT_RDP_DRIVE_ENABLED':'false'})
    if published:
     model['services']['guacd']['image']='cloners/puppeteer-graphics:r17-rc1'
     model['services']['mp4-renderer']={'image':'cloners/puppeteer-renderer:r17-rc1','profiles':['puppeteer-mp4-disabled']}
     model['x-puppeteer-drive']={'recipe':{'image':'cloners/puppeteer-graphics:r17-rc1'}}
    (deploy/'compose-managed.json').write_text(json.dumps(model))
   before_ctl=(deploy/'puppeteerctl').read_text()
   calls=root/'calls';calls.write_text('')
   release=version or ((SCRIPT.parent.parent/'VERSION').read_text().strip() if published else 'r17-rc11')
   env=dict(os.environ,PATH=str(binaries)+':'+os.environ['PATH'],CASE=case,RELEASE=release,CALLS=str(calls),DEPLOY=str(deploy),ENROLL_HELPER=str(SCRIPT.parent.parent/'backend/deploy/enroll-deployd.py'))
   if isinstance(upgrade_stage,dict): env['LC_ALL']='C'
   cmd=['bash',str(SCRIPT),'--dir',str(deploy)]+([] if published and not version else ['--version',release])+(['--check'] if check else [])+(['--enable-database-proxy','--database-proxy-bind','0.0.0.0'] if proxy else [])
   result=subprocess.run(cmd,env=env,stdout=subprocess.PIPE,stderr=subprocess.PIPE,universal_newlines=True)
   if repeat and result.returncode==0:
    result=subprocess.run(cmd,env=env,stdout=subprocess.PIPE,stderr=subprocess.PIPE,universal_newlines=True)
   log=calls.read_text(); actual=(config/'production.env').read_text()
   if isinstance(upgrade_stage,str):
    self.assertNotEqual(result.returncode,0)
    self.assertIn('independent upgrade or recovery is pending',result.stderr)
    self.assertEqual(actual,original)
    self.assertEqual(log,'')
    return
   self.assertEqual((config/'private-key').read_text(),'must-not-change')
   self.assertEqual((deploy/'compose.yaml').read_text(),'custom compose must remain')
   if not case or case in ('existing-proxy','auto-enroll','identity','same-schema'):
    self.assertEqual(result.returncode,0,result.stderr)
    if case=='same-schema': self.assertIn('Current schema: 165; target schema: 165',result.stdout)
    if check:
     self.assertEqual(actual,original);self.assertNotIn('"pull"',log);self.assertNotIn('"stop"',log)
    else:
     self.assertIn('cloners/puppeteer-server@sha256:',actual)
     self.assertIn('PUPPETEER_GRAPHICS_IMAGE='+('cloners/puppeteer-graphics@sha256:' if published else 'custom-graphics'),actual)
     if case=='auto-enroll':self.assertTrue((deploy/'auto-enrolled').is_file())
     if case=='identity':
      model=json.loads((deploy/'compose-runtime.json').read_text())
      self.assertEqual(model['services']['server']['volumes'][0]['source'],'appdata')
      self.assertEqual(model['services']['server']['volumes'][0]['target'],'/var/lib/puppeteer')
      self.assertIn('compose-runtime.json',(deploy/'puppeteerctl').read_text())
      self.assertIn('/var/lib/retired-product',log)
     if managed:
      model=json.loads((deploy/'compose-managed.json').read_text())
      self.assertIn('cloners/puppeteer-server@sha256:',model['services']['server']['image'])
      self.assertEqual(model['services']['server']['environment']['KEEP'],'secret')
      if budget:
       self.assertEqual(model['x-puppeteer-database-budget'],1)
       self.assertIn('docker ["image", "inspect",',log)
      if graphics:
       self.assertEqual(model['x-puppeteer-graphics'],{'version':1,'driveEnabled':'true'})
       self.assertEqual(model['services']['guacd']['image'],'cloners/puppeteer-graphics@sha256:'+'a'*64 if published else 'custom-graphics:1')
       if published:
        self.assertEqual(model['services']['mp4-renderer']['image'],'cloners/puppeteer-renderer@sha256:'+'a'*64)
        self.assertEqual(model['services']['mp4-renderer']['profiles'],['puppeteer-mp4-disabled'])
        self.assertEqual(model['x-puppeteer-drive']['recipe']['image'],'cloners/puppeteer-graphics@sha256:'+'a'*64)
       self.assertEqual(model['services']['guacd']['volumes'],['preserved:/storage'])
       self.assertEqual(model['services']['guacd']['labels']['io.puppeteer.managed.graphics'],'v1')
       if graphics=='disabled':
        self.assertEqual(model['services']['guacd']['profiles'],['puppeteer-graphics-disabled'])
        self.assertEqual(model['services']['server']['environment']['NT_GUACD_ADDR'],'')
        self.assertEqual(model['services']['server']['environment']['NT_RDP_DRIVE_ENABLED'],'false')
      self.assertTrue((config/'puppeteer-deployd').is_file())
      self.assertIn('systemctl ["stop", "puppeteer-deployd-puppeteer.service"]',log)
      self.assertIn('systemctl ["start", "puppeteer-deployd-puppeteer.service"]',log)

     self.assertEqual((deploy/'installed-version').read_text().strip(),release)
     backups=list((deploy/'backups').iterdir());self.assertEqual(len(backups),2 if repeat else 1)
     self.assertTrue((backups[0]/'SHA256SUMS').is_file())
     self.assertLess(log.index('"pull"'),log.index('"stop"'))
     self.assertIn('"--no-deps"',log)
     self.assertIn('"--force-recreate"',log)
     if proxy:
      overlay=json.loads((deploy/'database-proxy-managed.yaml').read_text())['services']['server']
      self.assertEqual(overlay['environment']['NT_DATABASE_PROXY_NAME'],'custom.example')
      self.assertEqual(len(overlay['ports']),1 if case=='existing-proxy' else 2)
      self.assertTrue(all(p['host_ip']=='0.0.0.0' for p in overlay['ports']))
      wrapper=(deploy/'puppeteerctl').read_text()
      self.assertIn(str(deploy/'custom.yaml'),wrapper)
      self.assertEqual(wrapper.count('database-proxy-managed.yaml'),1)
   else:
    self.assertNotEqual(result.returncode,0)
    self.assertFalse((deploy/'installed-version').exists())
    if case!='start-failure':self.assertEqual(actual,original)
    if case in ['invalid','downgrade','pull-failure','custom-listener','legacy-compose']:self.assertNotIn('"stop"',log)
    if case=='legacy-compose':
     self.assertIn('--wait-timeout',result.stderr)
     self.assertNotIn('"pull"',log)
    if case=='start-failure':self.assertEqual(log.count('"stop"'),2)
   if check or (case and case not in ['start-failure','existing-proxy','identity']):
    self.assertEqual((deploy/'puppeteerctl').read_text(),before_ctl)
    self.assertFalse((deploy/'database-proxy-managed.yaml').exists())
 def test_enable_proxy(self): self.run_case(proxy=True)
 def test_proxy_check(self): self.run_case(proxy=True,check=True)
 def test_proxy_repeat(self): self.run_case(proxy=True,repeat=True)
 def test_existing_mapping(self): self.run_case('existing-proxy',proxy=True)
 def test_custom_listener(self): self.run_case('custom-listener',proxy=True)
 def test_proxy_backup_failure(self): self.run_case('backup-failure',proxy=True)
 def test_success(self): self.run_case()
 def test_check(self): self.run_case(check=True)
 def test_untrusted_manifest(self): self.run_case('invalid')
 def test_downgrade(self): self.run_case('downgrade')
 def test_pull_failure(self): self.run_case('pull-failure')
 def test_backup_failure(self): self.run_case('backup-failure')
 def test_start_failure(self): self.run_case('start-failure')
 def test_pending_upgrade_blocks_manual_upgrade(self):
  for stage in ('queued','switching','committing','rolling_back','recovery_required','corrupt','succeeded'):
   with self.subTest(stage=stage):self.run_case(upgrade_stage=stage)

if __name__=='__main__': unittest.main()
