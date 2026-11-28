"""Run only against a disposable PDR PostgreSQL container; no production DSN accepted."""
import hashlib
import json
import os
from pathlib import Path
import subprocess
import unittest
import uuid

ROOT = Path(__file__).resolve().parents[1]


@unittest.skipUnless(os.environ.get('PDR_TEST_CONTAINER'), 'PDR_TEST_CONTAINER required')
class ProjectMigrationTest(unittest.TestCase):
    def test_upgrade_and_dump_restore(self):
        container = os.environ['PDR_TEST_CONTAINER']
        self.assertTrue(container.startswith('puppeteer-pdr-dev-') or container == 'nt-pdr-phase1-lab-postgres-1')
        db_user = 'pdr_lab' if container == 'nt-pdr-phase1-lab-postgres-1' else 'postgres'
        suffix = uuid.uuid4().hex[:12]
        source, target = f'pdr_upgrade_{suffix}', f'pdr_restore_{suffix}'

        class LabCommandError(subprocess.CalledProcessError):
            def __str__(self):
                return super().__str__() + '\n' + (self.stderr or '').strip()

        def run(*args, sql=None):
            try:
                return subprocess.run(['docker', 'exec', '-i', container, *args], input=sql,
                                      text=True, encoding='utf-8', capture_output=True, check=True).stdout.strip()
            except subprocess.CalledProcessError as error:
                raise LabCommandError(error.returncode, error.cmd, output=error.stdout, stderr=error.stderr) from None

        def query(database, sql):
            return run('psql', '-X', '-U', db_user, '-d', database, '-v', 'ON_ERROR_STOP=1', '-At', sql=sql)

        def migrate(path):
            version = int(path.name.split('_')[0])
            sql = path.read_text(encoding='utf-8')
            digest = hashlib.sha256(sql.encode()).hexdigest()
            query(source, f"BEGIN;\n{sql}\nINSERT INTO migration_history(version,checksum) VALUES({version},'{digest}');\nCOMMIT;")

        try:
            for database in (source, target):
                run('createdb', '-U', db_user, database)
            query(source, 'CREATE TABLE migration_history(version integer PRIMARY KEY, checksum text NOT NULL, applied_at timestamptz NOT NULL DEFAULT now());')
            for path in sorted((ROOT / 'backend/migrations').glob('[0-9]*_*.sql')):
                version = int(path.name.split('_')[0])
                if version > 110:
                    continue
                migrate(path)
            query(source, "INSERT INTO users(username,nickname,password_hash,type) VALUES('pdr-fixture','旧用户','not-a-login-hash','user');")
            self.assertEqual(query(source, 'SELECT schema_version FROM instance_state;'), '110')
            migrate(ROOT / 'backend/migrations/111_release_projects.sql')
            self.assertEqual(query(source, 'SELECT schema_version FROM instance_state;'), '111')
            self.assertEqual(query(source, "SELECT nickname FROM users WHERE username='pdr-fixture';"), '旧用户')
            query(source, "INSERT INTO release_projects(owner_id,slug,name,description,archived,version) SELECT id,'orders','订单服务','恢复验证',true,4 FROM users WHERE username='pdr-fixture';")
            migrate(ROOT / 'backend/migrations/112_release_configuration.sql')
            self.assertEqual(query(source, 'SELECT schema_version FROM instance_state;'), '112')
            query(source, "INSERT INTO release_components(project_id,slug,name,kind,runtime) SELECT id,'api','接口','web','go' FROM release_projects;")
            query(source, "INSERT INTO release_environments(project_id,slug,name,tier) SELECT id,'test','测试','test' FROM release_projects;")
            query(source, "INSERT INTO release_units(project_id,slug,name,component_id,environment_id,target_os,target_arch,mode) SELECT c.project_id,'api-test','测试部署',c.id,e.id,'linux','amd64','systemd' FROM release_components c JOIN release_environments e ON e.project_id=c.project_id;")
            migrate(ROOT / 'backend/migrations/113_release_unit_targets.sql')
            query(source, "INSERT INTO credentials(name,kind,username) VALUES('target-fixture','password','fixture'); INSERT INTO resource_registry(kind,display_name) VALUES('asset','target-fixture'); INSERT INTO assets(id,host,port,protocol,credential_id) SELECT r.id,'192.0.2.10',22,'ssh',c.id FROM resource_registry r CROSS JOIN credentials c WHERE r.display_name='target-fixture' AND c.name='target-fixture'; INSERT INTO release_unit_targets(project_id,unit_id,asset_id) SELECT u.project_id,u.id,a.id FROM release_units u CROSS JOIN assets a;")
            migrate(ROOT / 'backend/migrations/114_release_project_members.sql')
            query(source, "INSERT INTO users(username,nickname,password_hash,type) VALUES('member-fixture','协作者','not-a-login-hash','user'); INSERT INTO release_project_members(project_id,user_id,role) SELECT p.id,u.id,'viewer' FROM release_projects p CROSS JOIN users u WHERE u.username='member-fixture';")
            migrate(ROOT / 'backend/migrations/115_release_environment_variables.sql')
            # Structural ciphertext fixture; actual authenticated encryption and recovery verification are covered by Go integration tests.
            query(source, "INSERT INTO release_project_secrets(project_id,name,version) SELECT id,'TOKEN',2 FROM release_projects; INSERT INTO release_project_secret_versions(secret_id,project_id,version,sealed) SELECT s.id,s.project_id,v,decode(repeat('ab',29),'hex') FROM release_project_secrets s CROSS JOIN generate_series(1,2) v; INSERT INTO release_environment_variables(project_id,environment_id,name,secret_id,secret_version) SELECT e.project_id,e.id,'API_TOKEN',s.id,1 FROM release_environments e JOIN release_project_secrets s ON s.project_id=e.project_id; INSERT INTO release_environment_variables(project_id,environment_id,name,value) SELECT project_id,id,'PORT','8080' FROM release_environments;")
            migrate(ROOT / 'backend/migrations/116_release_unit_runtime.sql')
            self.assertEqual(query(source, 'SELECT count(*) FROM release_units WHERE runtime_config IS NULL;'), '1')
            runtime = {'process': {'executable': '/opt/订单/app', 'workingDirectory': '/opt/订单', 'arguments': ['--name', '订单 服务', ''], 'startTimeoutSeconds': 60, 'stopTimeoutSeconds': 30, 'runTimeoutSeconds': 0}, 'health': {'kind': 'none', 'port': 0, 'path': '', 'tls': False, 'expectedStatus': 0, 'timeoutSeconds': 0, 'intervalSeconds': 0, 'attempts': 0}}
            query(source, "UPDATE release_units SET runtime_config='" + json.dumps(runtime).replace("'", "''") + "'::jsonb;")
            migrate(ROOT / 'backend/migrations/117_release_artifacts.sql')
            query(source, "INSERT INTO release_artifacts(project_id,component_id,version,target_os,target_arch,sha256,filename,size,expanded_size,entry_count) SELECT project_id,id,'1.0.0','linux','amd64',encode(sha256('fixture'::bytea),'hex'),'app.zip',7,0,1 FROM release_components; INSERT INTO release_artifact_chunks SELECT id,0,'fixture'::bytea FROM release_artifacts;")
            migrate(ROOT / 'backend/migrations/118_release_unit_artifact.sql')
            self.assertEqual(query(source, 'SELECT count(*) FROM release_units WHERE artifact_id IS NULL;'), '1')
            query(source, 'UPDATE release_units u SET artifact_id=a.id FROM release_artifacts a WHERE a.component_id=u.component_id;')
            migrate(ROOT / 'backend/migrations/119_release_artifact_platform.sql')
            self.assertEqual(query(source, 'SELECT count(*) FROM release_artifacts WHERE platform_report IS NULL;'), '1')
            platform_report = {'version': 1, 'status': 'no-native-evidence', 'scannedFiles': 1, 'binaryFiles': 0, 'reviewFiles': 0, 'conflictFiles': 0, 'findings': [], 'truncated': False}
            query(source, "UPDATE release_artifacts SET platform_report='" + json.dumps(platform_report) + "'::jsonb;")
            migrate(ROOT / 'backend/migrations/120_release_versions.sql')
            self.assertEqual(query(source, 'SELECT count(*) FROM release_versions;'), '0')
            artifact_id = query(source, 'SELECT id FROM release_artifacts;')
            component_id = query(source, 'SELECT component_id FROM release_artifacts;')
            artifact_hash = query(source, 'SELECT sha256 FROM release_artifacts;')
            manifest = {'version': 1, 'items': [{'componentId': component_id, 'targetOS': 'linux', 'targetArch': 'amd64', 'artifactId': artifact_id, 'sha256': artifact_hash}]}
            manifest_hash = hashlib.sha256(json.dumps(manifest, separators=(',', ':')).encode()).hexdigest()
            query(source, "INSERT INTO release_versions(project_id,name,description,manifest_sha256) SELECT id,'1.0.0','组合恢复验证','" + manifest_hash + "' FROM release_projects; INSERT INTO release_version_items(version_id,project_id,component_id,target_os,target_arch,artifact_id,sha256) SELECT v.id,v.project_id,a.component_id,a.target_os,a.target_arch,a.id,a.sha256 FROM release_versions v JOIN release_artifacts a ON a.project_id=v.project_id;")
            migrate(ROOT / 'backend/migrations/121_release_plans.sql')
            self.assertEqual(query(source, 'SELECT count(*) FROM release_plans;'), '0')
            # Structural restore fixture. API tests verify real typed snapshot digests.
            plan_snapshot = {'version': 1, 'fixture': 'plan-snapshot-preservation', 'runtime': runtime, 'artifactId': artifact_id}
            plan_digest = hashlib.sha256(json.dumps(plan_snapshot, separators=(',', ':')).encode()).hexdigest()
            query(source, "INSERT INTO release_plans(project_id,unit_id,component_id,environment_id,release_version_id,manifest_sha256,name,snapshot,snapshot_sha256) SELECT u.project_id,u.id,u.component_id,u.environment_id,v.id,v.manifest_sha256,'restore-plan','" + json.dumps(plan_snapshot).replace("'", "''") + "'::jsonb,'" + plan_digest + "' FROM release_units u JOIN release_versions v ON v.project_id=u.project_id; INSERT INTO release_plan_targets SELECT p.id,p.project_id,t.asset_id FROM release_plans p JOIN release_unit_targets t ON t.unit_id=p.unit_id; INSERT INTO release_plan_secret_refs SELECT p.id,p.project_id,s.id,1 FROM release_plans p JOIN release_project_secrets s ON s.project_id=p.project_id;")
            migrate(ROOT / 'backend/migrations/122_release_preflight_reports.sql')
            self.assertEqual(query(source, 'SELECT count(*) FROM release_preflight_reports;'), '0')
            preflight_evidence = {'version': 1, 'scope': 'control-plane-v1', 'checks': [{'code': 'executor', 'status': 'blocked', 'message': '执行器尚未开放'}], 'targets': [], 'platformReport': None}
            query(source, "INSERT INTO release_preflight_reports(plan_id,project_id,snapshot_sha256,project_version,checked_by,checked_at,expires_at,evidence) SELECT p.id,p.project_id,p.snapshot_sha256,4,u.id,now(),now()+interval '5 minutes','" + json.dumps(preflight_evidence).replace("'", "''") + "'::jsonb FROM release_plans p CROSS JOIN users u WHERE u.username='pdr-fixture';")
            migrate(ROOT / 'backend/migrations/123_release_probe_runs.sql')
            self.assertEqual(query(source, 'SELECT count(*) FROM release_probe_runs;'), '0')
            query(source, "INSERT INTO release_probe_runs(project_id,plan_id,snapshot_sha256,actor_id,idempotency_key) SELECT p.project_id,p.id,p.snapshot_sha256,u.id,gen_random_uuid() FROM release_plans p CROSS JOIN users u WHERE u.username='pdr-fixture'; INSERT INTO release_probe_steps(run_id,project_id,plan_id,asset_id,target_os,target_arch) SELECT r.id,r.project_id,r.plan_id,t.asset_id,'linux','amd64' FROM release_probe_runs r JOIN release_plan_targets t ON t.plan_id=r.plan_id; INSERT INTO release_probe_events(run_id,from_state,to_state,reason) SELECT id,'','queued','' FROM release_probe_runs;")
            probe_run_id = query(source, 'SELECT id FROM release_probe_runs;')
            query(source, "INSERT INTO agent_registration_tokens(token_hash,name,network_scope,created_by) SELECT repeat('a',64),'probe-restore','{}',id FROM users WHERE username='pdr-fixture'; INSERT INTO agent_gateway_configs(registration_id,name,credential_hash,os,arch,version,network_scope) SELECT id,'probe-restore',repeat('b',64),'linux','amd64','fixture','{}' FROM agent_registration_tokens WHERE name='probe-restore';")
            migrate(ROOT / 'backend/migrations/124_agent_probe_binding.sql')
            self.assertEqual(query(source, 'SELECT probe_asset_id IS NULL AND probe_asset_version IS NULL AND probe_binding_version=1 FROM agent_gateway_configs;'), 't')
            query(source, "UPDATE agent_gateway_configs SET probe_asset_id=r.id,probe_asset_version=r.version,probe_binding_version=2 FROM resource_registry r WHERE r.display_name='target-fixture';")
            probe_binding = query(source, "SELECT probe_asset_id||'|'||probe_asset_version||'|'||probe_binding_version FROM agent_gateway_configs;")
            with self.assertRaises(subprocess.CalledProcessError):
                query(source, 'UPDATE agent_gateway_configs SET probe_asset_version=NULL;')
            migrate(ROOT / 'backend/migrations/125_release_probe_expiry_index.sql')
            self.assertEqual(query(source, "SELECT to_regclass('release_probe_expiry_scan') IS NOT NULL;"), 't')
            migrate(ROOT / 'backend/migrations/126_release_probe_reconciliation.sql')
            self.assertEqual(query(source, 'SELECT reconciled_at IS NULL AND reconciled_by IS NULL AND reconciliation_note IS NULL FROM release_probe_steps;'), 't')
            # Structural dump fixture; Go tests validate real request digests,
            # proof authorization, deadline checks and atomic reconciliation.
            query(source, "UPDATE release_probe_steps SET state='unknown',reason='dispatch_result_unknown',lease_epoch=1,claim_token=gen_random_uuid(),request='{\"operation\":\"probe.host\"}',request_sha256=repeat('a',64),started_at=now()-interval '3 minutes',deadline=now()-interval '2 minutes',ended_at=now()-interval '2 minutes',reconciled_at=now()-interval '1 minute',reconciled_by=(SELECT actor_id FROM release_probe_runs),reconciliation_note='review preserved'; INSERT INTO release_probe_events(run_id,from_state,to_state,reason) SELECT id,'queued','running','' FROM release_probe_runs; INSERT INTO release_probe_events(run_id,from_state,to_state,reason) SELECT id,'running','unknown','dispatch_result_unknown' FROM release_probe_runs; INSERT INTO release_probe_events(run_id,from_state,to_state,reason) SELECT id,'unknown','unknown','reservation_released' FROM release_probe_runs;")
            review = query(source, "SELECT reconciled_at||'|'||reconciled_by||'|'||reconciliation_note FROM release_probe_steps;")
            migrate(ROOT / 'backend/migrations/127_release_environment_policy.sql')
            self.assertEqual(query(source, 'SELECT access_policy IS NULL FROM release_environments;'), 't')
            environment_policy = {'configure': [], 'deploy': [], 'approve': [], 'operate': [], 'requireApproval': True}
            query(source, "UPDATE release_environments SET access_policy='" + json.dumps(environment_policy) + "'::jsonb;")
            migrate(ROOT / 'backend/migrations/128_release_plan_reviews.sql')
            query(source, "INSERT INTO release_plan_reviews(project_id,plan_id,snapshot_sha256,project_version,requester_id,idempotency_key,reason) SELECT p.project_id,p.id,p.snapshot_sha256,4,u.id,gen_random_uuid(),'review restore' FROM release_plans p CROSS JOIN users u WHERE u.username='pdr-fixture';")
            review_id = query(source, 'SELECT id FROM release_plan_reviews;')
            migrate(ROOT / 'backend/migrations/129_release_file_runs.sql')
            migrate(ROOT / 'backend/migrations/130_release_file_reconciliation.sql')
            migrate(ROOT / 'backend/migrations/131_release_sources.sql')
            migrate(ROOT / 'backend/migrations/132_release_build_runs.sql')
            migrate(ROOT / 'backend/migrations/133_release_file_rollback_plans.sql')
            migrate(ROOT / 'backend/migrations/134_release_ai_context.sql')
            migrate(ROOT / 'backend/migrations/135_release_service_runs.sql')
            migrate(ROOT / 'backend/migrations/136_release_notifications.sql')
            migrate(ROOT / 'backend/migrations/137_release_service_operations.sql')
            migrate(ROOT / 'backend/migrations/138_release_operation_resolution.sql')
            migrate(ROOT / 'backend/migrations/139_release_artifact_retention.sql')
            self.assertEqual(query(source, 'SELECT artifact_keep_count FROM release_projects;'), '0')
            query(source, 'UPDATE release_projects SET artifact_keep_count=3;')
            migrate(ROOT / 'backend/migrations/140_release_windows_runs.sql')
            migrate(ROOT / 'backend/migrations/141_release_github_builds.sql')
            migrate(ROOT / 'backend/migrations/142_release_template_versions.sql')
            migrate(ROOT / 'backend/migrations/143_release_file_recovery_results.sql')
            migrate(ROOT / 'backend/migrations/144_release_windows_operations.sql')
            migrate(ROOT / 'backend/migrations/145_release_windows_rollback_plans.sql')
            migrate(ROOT / 'backend/migrations/146_release_file_operations.sql')
            migrate(ROOT / 'backend/migrations/147_release_host_preparations.sql')
            migrate(ROOT / 'backend/migrations/148_release_plan_promotions.sql')
            migrate(ROOT / 'backend/migrations/149_release_plan_hooks.sql')
            migrate(ROOT / 'backend/migrations/150_release_plan_schedules.sql')
            migrate(ROOT / 'backend/migrations/151_release_plan_service_grants.sql')
            migrate(ROOT / 'backend/migrations/152_release_rollouts.sql')
            migrate(ROOT / 'backend/migrations/153_release_task_archives.sql')
            migrate(ROOT / 'backend/migrations/154_release_recovery.sql')
            migrate(ROOT / 'backend/migrations/155_release_task_bindings.sql')
            migrate(ROOT / 'backend/migrations/156_release_installer_observations.sql')
            migrate(ROOT / 'backend/migrations/157_release_task_binding_reviews.sql')
            migrate(ROOT / 'backend/migrations/158_generated_project_secrets.sql')
            migrate(ROOT / 'backend/migrations/159_release_desktop_sessions.sql')
            query(source, "INSERT INTO release_sources(project_id,component_id,name,kind,endpoint,job,username,secret_id,secret_version) SELECT c.project_id,c.id,'restored Jenkins','jenkins','https://ci.example.test','app','fixture',v.secret_id,v.version FROM release_components c JOIN release_project_secret_versions v ON v.project_id=c.project_id AND v.version=1; INSERT INTO release_source_imports(project_id,source_id,actor_id,idempotency_key,request_sha256,artifact_id,selection,sha256) SELECT s.project_id,s.id,u.id,gen_random_uuid(),repeat('d',64),a.id,jsonb_build_object('job','app','runId',1,'artifactPath','app.zip','sha256',a.sha256),a.sha256 FROM release_sources s JOIN release_artifacts a ON a.project_id=s.project_id CROSS JOIN users u WHERE u.username='pdr-fixture';")
            source_id = query(source, 'SELECT id FROM release_sources;')
            source_import_id = query(source, 'SELECT id FROM release_source_imports;')
            query(source, "INSERT INTO release_build_runs(project_id,source_id,source_version,actor_id,idempotency_key,state,queue_id,build_number) SELECT s.project_id,s.id,s.version,u.id,gen_random_uuid(),'running',42,8 FROM release_sources s CROSS JOIN users u WHERE u.username='pdr-fixture';")
            build_run_id = query(source, 'SELECT id FROM release_build_runs;')
            query(source, "INSERT INTO release_file_instances(project_id,unit_id,asset_id,runner_id) SELECT p.project_id,p.unit_id,t.asset_id,g.id FROM release_plans p JOIN release_plan_targets t ON t.plan_id=p.id CROSS JOIN agent_gateway_configs g; INSERT INTO release_file_runs(project_id,unit_id,asset_id,plan_id,actor_id,idempotency_key,snapshot_sha256) SELECT p.project_id,p.unit_id,t.asset_id,p.id,u.id,gen_random_uuid(),p.snapshot_sha256 FROM release_plans p JOIN release_plan_targets t ON t.plan_id=p.id CROSS JOIN users u WHERE u.username='pdr-fixture'; INSERT INTO release_file_events(run_id,from_state,to_state,reason) SELECT id,'','queued','' FROM release_file_runs;")
            file_run_id = query(source, 'SELECT id FROM release_file_runs;')
            self.assertEqual(query(source, 'SELECT rollback_run_id IS NULL AND rollback_actor_id IS NULL AND rollback_key IS NULL AND rollback_unit_version IS NULL FROM release_plans;'), 't')
            # Synthetic reference fixture checks storage/restore only; the real
            # successful-run/older-version guards are exercised through the API.
            query(source, "UPDATE release_plans SET rollback_run_id=(SELECT id FROM release_file_runs),rollback_actor_id=(SELECT actor_id FROM release_file_runs),rollback_key=gen_random_uuid(),rollback_unit_version=5;")
            rollback_binding = query(source, "SELECT rollback_run_id||'|'||rollback_actor_id||'|'||rollback_key||'|'||rollback_unit_version FROM release_plans WHERE promotion_source_plan_id IS NULL;")
            with self.assertRaises(subprocess.CalledProcessError):
                query(source, 'UPDATE release_plans SET rollback_unit_version=NULL;')

            # Restore both the intra-project plan reference and its frozen evidence.
            query(source, """INSERT INTO release_plans(
                project_id,unit_id,component_id,environment_id,release_version_id,manifest_sha256,
                name,snapshot,snapshot_sha256,promotion_source_plan_id,promotion_run_ids)
                SELECT p.project_id,p.unit_id,p.component_id,p.environment_id,p.release_version_id,
                       p.manifest_sha256,'restored-promotion',p.snapshot,p.snapshot_sha256,p.id,ARRAY[r.id]
                FROM release_plans p JOIN release_file_runs r ON r.plan_id=p.id""")
            promotion_evidence = """SELECT s.name || '|' || p.promotion_run_ids[1]::text
                FROM release_plans p JOIN release_plans s ON (s.id,s.project_id)=(p.promotion_source_plan_id,p.project_id)
                WHERE p.name='restored-promotion'"""
            delivery_id = str(uuid.uuid4())
            body_hash = hashlib.sha256(b'{"event":"promote"}').hexdigest()
            query(source, f"""INSERT INTO release_plan_hooks(
                project_id,actor_id,name,unit_id,source_plan_id,secret_id,secret_version,
                unit_version,component_version,environment_version,target_sha256)
                SELECT p.project_id,pr.owner_id,'restore-hook',p.unit_id,p.id,s.id,1,
                       u.version,c.version,e.version,p.snapshot_sha256
                FROM release_plans p JOIN release_projects pr ON pr.id=p.project_id
                JOIN release_units u ON u.id=p.unit_id JOIN release_components c ON c.id=u.component_id
                JOIN release_environments e ON e.id=u.environment_id
                JOIN release_project_secrets s ON s.project_id=p.project_id WHERE p.name='restore-plan';
                INSERT INTO release_plan_hook_deliveries(hook_id,project_id,delivery_id,plan_id,body_sha256)
                SELECT h.id,h.project_id,'{delivery_id}',p.id,'{body_hash}' FROM release_plan_hooks h
                JOIN release_plans p ON p.promotion_source_plan_id=h.source_plan_id;""")
            hook_evidence = """SELECT h.name||'|'||h.enabled||'|'||h.secret_version||'|'||h.target_sha256
                ||'|'||d.delivery_id||'|'||d.body_sha256||'|'||p.name
                FROM release_plan_hooks h JOIN release_plan_hook_deliveries d ON d.hook_id=h.id
                JOIN release_plans p ON p.id=d.plan_id"""
            expected_hook = f'restore-hook|true|1|{plan_digest}|{delivery_id}|{body_hash}|restored-promotion'
            schedule_key = str(uuid.uuid4())
            query(source, f"""INSERT INTO release_plan_schedules(
                project_id,actor_id,source_ip,idempotency_key,request_sha256,name,unit_id,source_plan_id,
                target_sha256,scheduled_at,expires_at,state,plan_id,finished_at)
                SELECT h.project_id,h.actor_id,'192.0.2.15',k.id,h.target_sha256,k.name,h.unit_id,h.source_plan_id,
                       h.target_sha256,k.due,k.due+interval '10 minutes',k.state,
                       CASE WHEN k.state='created' THEN d.plan_id END,
                       CASE WHEN k.state='created' THEN k.due END
                FROM release_plan_hooks h JOIN release_plan_hook_deliveries d ON d.hook_id=h.id
                CROSS JOIN (VALUES
                    ('{schedule_key}'::uuid,'restore-pending','pending','2030-02-01T00:00:00Z'::timestamptz),
                    (gen_random_uuid(),'restore-created','created','2026-02-01T00:00:00Z'::timestamptz)
                ) k(id,name,state,due);""")
            schedule_evidence = """SELECT s.name,s.state,src.name,COALESCE(draft.name,''),host(s.source_ip),
                       s.target_sha256,s.expires_at-s.scheduled_at
                FROM release_plan_schedules s JOIN release_plans src ON src.id=s.source_plan_id
                LEFT JOIN release_plans draft ON draft.id=s.plan_id ORDER BY s.name"""
            expected_schedules = (f'restore-created|created|restore-plan|restored-promotion|192.0.2.15|{plan_digest}|00:10:00\n'
                                  f'restore-pending|pending|restore-plan||192.0.2.15|{plan_digest}|00:10:00')
            service_delivery_id = str(uuid.uuid4())
            service_request_hash = hashlib.sha256(service_delivery_id.encode('ascii')).hexdigest()
            query(source, f"""INSERT INTO oauth_clients(name,secret_hash,redirect_uris,scopes,client_credentials,enabled)
                VALUES('restore-ci',repeat('b',64),'{{}}','{{service}}',true,true);
                INSERT INTO release_plan_service_grants(project_id,actor_id,client_id,name,unit_id,source_plan_id,
                    unit_version,component_version,environment_version,target_sha256)
                SELECT h.project_id,h.actor_id,c.id,'restore-service',h.unit_id,h.source_plan_id,
                       h.unit_version,h.component_version,h.environment_version,h.target_sha256
                FROM release_plan_hooks h CROSS JOIN oauth_clients c WHERE c.name='restore-ci';
                INSERT INTO release_plan_service_deliveries(grant_id,project_id,delivery_id,plan_id,request_sha256)
                SELECT g.id,g.project_id,'{service_delivery_id}',p.id,'{service_request_hash}' FROM release_plan_service_grants g
                JOIN release_plans p ON p.promotion_source_plan_id=g.source_plan_id;""")
            service_evidence = """SELECT c.name,g.enabled,src.name,p.name,g.target_sha256,d.delivery_id,d.request_sha256
                FROM release_plan_service_grants g JOIN oauth_clients c ON c.id=g.client_id
                JOIN release_plan_service_deliveries d ON d.grant_id=g.id
                JOIN release_plans p ON p.id=d.plan_id JOIN release_plans src ON src.id=g.source_plan_id"""
            expected_service = f'restore-ci|t|restore-plan|restored-promotion|{plan_digest}|{service_delivery_id}|{service_request_hash}'
            self.assertEqual(query(source, 'SELECT schema_version FROM instance_state;'), '159')
            query(source, """INSERT INTO release_desktop_challenges
                (id,project_id,plan_id,asset_id,operator_id,issued_at,expires_at,challenge,public_key,observed_at,state,payload,signature)
                SELECT gen_random_uuid(),p.project_id,p.id,t.asset_id,u.id,now(),now()+interval '5 minutes',
                       '{}'::jsonb,decode('01','hex'),now(),'not_running',decode('02','hex'),decode('03','hex')
                FROM release_plans p JOIN release_plan_targets t ON t.plan_id=p.id CROSS JOIN users u
                WHERE p.name='restore-plan' AND u.username='pdr-fixture' LIMIT 1;""")
            for name in ('160_release_traffic.sql', '161_windows_container_runs.sql', '162_release_kubernetes.sql',
                         '163_release_ai_repairs.sql', '164_release_desktop_actions.sql', '165_desktop_distribution_batches.sql'):
                migrate(ROOT / 'backend/migrations' / name)
            dump = f'/tmp/{source}.dump'
            run('pg_dump', '-U', db_user, '-d', source, '-Fc', '-f', dump)
            run('pg_restore', '-U', db_user, '-d', target, '--exit-on-error', '--no-owner', '--no-acl', dump)
            self.assertEqual(query(target, "SELECT p.slug||'|'||p.name||'|'||p.archived||'|'||p.version||'|'||u.username FROM release_projects p JOIN users u ON u.id=p.owner_id;"), 'orders|订单服务|true|4|pdr-fixture')
            self.assertEqual(query(target, "SELECT count(*) FROM permissions WHERE action='project.manage';"), '1')
            self.assertEqual(query(target, 'SELECT schema_version FROM instance_state;'), '165')
            self.assertEqual(query(target, "SELECT state,claimed_at IS NULL,encode(signature,'hex') FROM release_desktop_challenges;"), 'not_running|t|03')
            self.assertEqual(query(target, 'SELECT purpose FROM release_project_secrets;'), 'legacy')
            self.assertEqual(query(target, service_evidence), expected_service)
            self.assertEqual(query(target, schedule_evidence), expected_schedules)
            self.assertEqual(query(target, "SELECT idempotency_key FROM release_plan_schedules WHERE state='pending';"), schedule_key)
            self.assertEqual(query(target, hook_evidence), expected_hook)
            self.assertEqual(query(target, promotion_evidence), 'restore-plan|' + file_run_id)
            self.assertEqual(query(target, 'SELECT artifact_keep_count FROM release_projects;'), '3')
            self.assertEqual(query(target, "SELECT rollback_run_id||'|'||rollback_actor_id||'|'||rollback_key||'|'||rollback_unit_version FROM release_plans WHERE promotion_source_plan_id IS NULL;"), rollback_binding)
            self.assertEqual(query(target, 'SELECT id FROM release_build_runs;'), build_run_id)
            self.assertEqual(query(target, "SELECT state||'|'||queue_id||'|'||build_number FROM release_build_runs;"), 'running|42|8')
            with self.assertRaises(subprocess.CalledProcessError):
                query(target, "INSERT INTO release_build_runs(project_id,source_id,source_version,actor_id,idempotency_key) SELECT project_id,source_id,source_version,actor_id,gen_random_uuid() FROM release_build_runs;")
            self.assertEqual(query(target, 'SELECT id FROM release_sources;'), source_id)
            self.assertEqual(query(target, 'SELECT id FROM release_source_imports;'), source_import_id)
            self.assertEqual(query(target, 'SELECT artifact_id FROM release_source_imports;'), artifact_id)
            self.assertEqual(query(target, "SELECT probe_asset_id||'|'||probe_asset_version||'|'||probe_binding_version FROM agent_gateway_configs;"), probe_binding)
            self.assertEqual(query(target, "SELECT u.slug||'|'||c.runtime||'|'||e.tier||'|'||u.target_os||'|'||u.mode FROM release_units u JOIN release_components c ON c.id=u.component_id JOIN release_environments e ON e.id=u.environment_id;"), 'api-test|go|test|linux|systemd')
            self.assertEqual(query(target, 'SELECT max(version) FROM migration_history;'), '165')
            self.assertEqual(json.loads(query(target, 'SELECT platform_report FROM release_artifacts;')), platform_report)
            self.assertEqual(query(target, 'SELECT manifest_sha256 FROM release_versions;'), manifest_hash)
            self.assertEqual(query(target, 'SELECT snapshot_sha256 FROM release_plans WHERE promotion_source_plan_id IS NULL;'), plan_digest)
            self.assertEqual(query(target, 'SELECT snapshot_sha256 FROM release_preflight_reports;'), plan_digest)
            self.assertEqual(query(target, 'SELECT id FROM release_probe_runs;'), probe_run_id)
            self.assertEqual(json.loads(query(target, 'SELECT access_policy FROM release_environments;')), environment_policy)
            self.assertEqual(query(target, 'SELECT id FROM release_plan_reviews;'), review_id)
            self.assertEqual(query(target, 'SELECT id FROM release_file_runs;'), file_run_id)
            self.assertEqual(query(target, 'SELECT count(*) FROM release_file_events;'), '1')
            self.assertEqual(query(target, 'SELECT revision=0 AND lease_epoch=0 AND NOT quarantined FROM release_file_instances;'), 't')
            self.assertEqual(query(target, "SELECT to_regclass('release_probe_expiry_scan') IS NOT NULL;"), 't')
            self.assertEqual(query(target, 'SELECT state FROM release_probe_steps;'), 'unknown')
            self.assertEqual(query(target, 'SELECT count(*) FROM release_probe_events;'), '4')
            self.assertEqual(query(target, "SELECT reconciled_at||'|'||reconciled_by||'|'||reconciliation_note FROM release_probe_steps;"), review)
            self.assertEqual(json.loads(query(target, 'SELECT evidence FROM release_preflight_reports;')), preflight_evidence)
            self.assertEqual(json.loads(query(target, 'SELECT snapshot FROM release_plans WHERE promotion_source_plan_id IS NULL;')), plan_snapshot)
            for table in ('release_plan_targets', 'release_plan_secret_refs'):
                self.assertEqual(query(target, f'SELECT count(*) FROM {table};'), '1')
            for statement in ('DELETE FROM release_versions;', 'DELETE FROM assets;', 'DELETE FROM release_project_secret_versions;'):
                with self.assertRaises(subprocess.CalledProcessError):
                    query(target, statement)
            self.assertEqual(query(target, 'SELECT artifact_id::text FROM release_version_items;'), artifact_id)
            with self.assertRaises(subprocess.CalledProcessError):
                query(target, "UPDATE release_artifacts SET sha256=repeat('0',64);")
            self.assertEqual(query(target, "SELECT u.slug||'|'||a.version FROM release_units u JOIN release_artifacts a ON a.id=u.artifact_id;"), 'api-test|1.0.0')
            with self.assertRaises(subprocess.CalledProcessError):
                query(target, 'DELETE FROM release_artifacts;')
            with self.assertRaises(subprocess.CalledProcessError):
                query(target, "UPDATE release_units SET target_arch='arm64';")
            self.assertEqual(query(target, "SELECT a.version||'|'||(a.sha256=encode(sha256(c.payload),'hex')) FROM release_artifacts a JOIN release_artifact_chunks c ON c.artifact_id=a.id;"), '1.0.0|true')
            # Control-plane restore retains metadata while excluding artifact bytes.
            control = f'pdr_control_{suffix}'
            run('createdb', '-U', db_user, control)
            try:
                control_dump = f'/tmp/{control}.dump'
                run('pg_dump', '-U', db_user, '-d', source, '-Fc', '--exclude-table-data=release_artifact_chunks', '-f', control_dump)
                run('pg_restore', '-U', db_user, '-d', control, '--exit-on-error', '--no-owner', '--no-acl', control_dump)
                self.assertEqual(query(control, promotion_evidence), 'restore-plan|' + file_run_id)
                self.assertEqual(query(control, hook_evidence), expected_hook)
                self.assertEqual(query(control, schedule_evidence), expected_schedules)
                self.assertEqual(query(control, service_evidence), expected_service)
                self.assertEqual(query(control, 'SELECT count(*) FROM release_artifacts;'), '1')
                self.assertEqual(query(control, 'SELECT id FROM release_source_imports;'), source_import_id)
                self.assertEqual(query(control, 'SELECT id FROM release_build_runs;'), build_run_id)
                self.assertEqual(query(control, "SELECT rollback_run_id||'|'||rollback_actor_id||'|'||rollback_key||'|'||rollback_unit_version FROM release_plans WHERE promotion_source_plan_id IS NULL;"), rollback_binding)
                self.assertEqual(query(control, 'SELECT count(*) FROM release_artifact_chunks;'), '0')
                self.assertEqual(query(control, "SELECT probe_asset_id||'|'||probe_asset_version||'|'||probe_binding_version FROM agent_gateway_configs;"), probe_binding)
                self.assertEqual(query(control, 'SELECT manifest_sha256 FROM release_versions;'), manifest_hash)
                self.assertEqual(query(control, 'SELECT snapshot_sha256 FROM release_plans WHERE promotion_source_plan_id IS NULL;'), plan_digest)
                self.assertEqual(query(control, 'SELECT snapshot_sha256 FROM release_preflight_reports;'), plan_digest)
                self.assertEqual(query(control, 'SELECT id FROM release_probe_runs;'), probe_run_id)
                self.assertEqual(query(control, "SELECT to_regclass('release_probe_expiry_scan') IS NOT NULL;"), 't')
                self.assertEqual(query(control, 'SELECT state FROM release_probe_steps;'), 'unknown')
                self.assertEqual(query(control, 'SELECT count(*) FROM release_probe_events;'), '4')
                self.assertEqual(query(control, "SELECT reconciled_at||'|'||reconciled_by||'|'||reconciliation_note FROM release_probe_steps;"), review)
                # The restored index allows a new queued run beside the reviewed
                # unknown, but still excludes a second active reservation.
                query(control, "INSERT INTO release_probe_runs(project_id,plan_id,snapshot_sha256,actor_id,idempotency_key) SELECT project_id,plan_id,snapshot_sha256,actor_id,gen_random_uuid() FROM release_probe_runs LIMIT 1; INSERT INTO release_probe_steps(run_id,project_id,plan_id,asset_id,target_os,target_arch) SELECT r.id,r.project_id,r.plan_id,t.asset_id,'linux','amd64' FROM release_probe_runs r JOIN release_plan_targets t ON t.plan_id=r.plan_id WHERE NOT EXISTS(SELECT 1 FROM release_probe_steps s WHERE s.run_id=r.id);")
                with self.assertRaises(subprocess.CalledProcessError):
                    query(control, "UPDATE release_probe_steps SET reconciled_at=NULL,reconciled_by=NULL,reconciliation_note=NULL WHERE state='unknown';")
                self.assertEqual(json.loads(query(control, 'SELECT evidence FROM release_preflight_reports;')), preflight_evidence)
                self.assertEqual(json.loads(query(control, 'SELECT snapshot FROM release_plans WHERE promotion_source_plan_id IS NULL;')), plan_snapshot)
                for table in ('release_plan_targets', 'release_plan_secret_refs'):
                    self.assertEqual(query(control, f'SELECT count(*) FROM {table};'), '1')
                with self.assertRaises(subprocess.CalledProcessError):
                    query(control, 'DELETE FROM release_versions;')
                self.assertEqual(query(control, 'SELECT artifact_id::text FROM release_version_items;'), artifact_id)
                query(control, 'UPDATE release_units SET artifact_id=NULL;')
                with self.assertRaises(subprocess.CalledProcessError):
                    query(control, 'DELETE FROM release_artifacts;')
                query(control, 'UPDATE release_units SET artifact_id=(SELECT id FROM release_artifacts);')
                self.assertEqual(query(control, 'SELECT count(*) FROM release_units u JOIN release_artifacts a ON a.id=u.artifact_id;'), '1')
                self.assertEqual(json.loads(query(control, 'SELECT platform_report FROM release_artifacts;')), platform_report)
                with self.assertRaises(subprocess.CalledProcessError):
                    query(control, 'DELETE FROM release_artifacts;')
            finally:
                run('dropdb', '-U', db_user, '--if-exists', control)
            self.assertEqual(json.loads(query(target, 'SELECT runtime_config FROM release_units;')), runtime)
            self.assertEqual(query(target, "SELECT v.name||'|'||s.name||'|'||v.secret_version||'|'||s.version FROM release_environment_variables v JOIN release_project_secrets s ON s.id=v.secret_id;"), 'API_TOKEN|TOKEN|1|2')
            self.assertEqual(query(target, "SELECT value FROM release_environment_variables WHERE name='PORT';"), '8080')
            self.assertEqual(query(target, "SELECT count(*) FROM release_project_secret_versions WHERE encode(sealed,'hex')=repeat('ab',29);"), '2')
            with self.assertRaises(subprocess.CalledProcessError):
                query(target, 'DELETE FROM release_project_secrets;')
            self.assertEqual(query(target, "SELECT u.username||'|'||m.role FROM release_project_members m JOIN users u ON u.id=m.user_id;"), 'member-fixture|viewer')
            self.assertEqual(query(target, "SELECT u.slug||'|'||a.protocol FROM release_unit_targets t JOIN release_units u ON u.id=t.unit_id JOIN assets a ON a.id=t.asset_id;"), 'api-test|ssh')
            with self.assertRaises(subprocess.CalledProcessError):
                query(target, 'DELETE FROM release_components;')
            with self.assertRaises(subprocess.CalledProcessError):
                query(target, 'DELETE FROM resource_registry;')
            with self.assertRaises(subprocess.CalledProcessError):
                query(target, 'DELETE FROM release_units;')
            # Raw dump restore preserves records; application quarantine is covered
            # by TestProjectProbeRunsAuditCancellationAndRestore, not simulated here.
            with self.assertRaises(subprocess.CalledProcessError):
                query(target, 'DELETE FROM release_plans;')
            query(target, 'DELETE FROM release_probe_events; DELETE FROM release_probe_steps; DELETE FROM release_probe_runs;')
            with self.assertRaises(subprocess.CalledProcessError):
                query(target, 'DELETE FROM release_plans;')
            with self.assertRaises(subprocess.CalledProcessError):
                query(target, 'DELETE FROM release_file_runs;')
            query(target, 'UPDATE release_plans SET rollback_run_id=NULL,rollback_actor_id=NULL,rollback_key=NULL,rollback_unit_version=NULL; DELETE FROM release_file_events; DELETE FROM release_file_runs; DELETE FROM release_file_instances;')
            query(target, 'DELETE FROM release_plan_reviews;')
            query(target, "DELETE FROM release_plans WHERE name='restored-promotion';")
            self.assertEqual(query(target, 'SELECT plan_id IS NULL FROM release_plan_hook_deliveries;'), 't')
            with self.assertRaises(subprocess.CalledProcessError):
                query(target, 'INSERT INTO release_plan_hook_deliveries SELECT * FROM release_plan_hook_deliveries;')
            with self.assertRaises(subprocess.CalledProcessError):
                query(target, "DELETE FROM release_plans WHERE name='restore-plan';")
            query(target, 'UPDATE release_plan_hooks SET enabled=false,version=version+1;')
            self.assertEqual(query(target, 'SELECT plan_id IS NULL FROM release_plan_service_deliveries;'), 't')
            with self.assertRaises(subprocess.CalledProcessError):
                query(target, "DELETE FROM oauth_clients WHERE name='restore-ci';")
            query(target, 'UPDATE release_plan_service_grants SET enabled=false,version=version+1;')
            query(target, "DELETE FROM oauth_clients WHERE name='restore-ci';")
            self.assertEqual(query(target, "SELECT plan_id IS NULL FROM release_plan_schedules WHERE state='created';"), 't')
            with self.assertRaises(subprocess.CalledProcessError):
                query(target, "DELETE FROM release_plans WHERE name='restore-plan';")
            query(target, """UPDATE release_plan_schedules SET state='canceled',reason='restored',
                finished_at=now(),version=version+1 WHERE state='pending';""")
            query(target, 'DELETE FROM release_plans;')
            self.assertEqual(query(target, 'SELECT source_plan_id IS NULL FROM release_plan_hooks;'), 't')
            self.assertEqual(query(target, 'SELECT count(*) FROM release_preflight_reports;'), '0')
            for table in ('release_plan_targets', 'release_plan_secret_refs'):
                self.assertEqual(query(target, f'SELECT count(*) FROM {table};'), '0')
            query(target, 'DELETE FROM release_units;')
            with self.assertRaises(subprocess.CalledProcessError):
                query(target, 'DELETE FROM release_components;')
            with self.assertRaises(subprocess.CalledProcessError):
                query(target, 'DELETE FROM release_artifacts;')
            query(target, 'DELETE FROM release_versions;')
            self.assertEqual(query(target, 'SELECT count(*) FROM release_version_items;'), '0')
            query(target, 'DELETE FROM release_artifacts;')
            self.assertEqual(query(target, 'SELECT count(*) FROM release_artifact_chunks;'), '0')
            self.assertEqual(query(target, 'SELECT count(*) FROM release_unit_targets;'), '0')
            self.assertEqual(query(target, 'SELECT artifact_id IS NULL FROM release_source_imports;'), 't')
            query(target, 'DELETE FROM release_build_runs; DELETE FROM release_source_imports; DELETE FROM release_sources;')
            query(target, 'DELETE FROM release_environments; DELETE FROM release_project_secrets;')
            self.assertEqual(query(target, 'SELECT count(*) FROM release_environment_variables;'), '0')
            self.assertEqual(query(target, 'SELECT count(*) FROM release_project_secret_versions;'), '0')
            self.assertEqual(query(target, 'SELECT unit_id IS NULL AND secret_id IS NULL FROM release_plan_hooks;'), 't')
            self.assertEqual(query(target, 'SELECT delivery_id FROM release_plan_hook_deliveries;'), delivery_id)
            self.assertEqual(query(target, 'SELECT bool_and(unit_id IS NULL AND source_plan_id IS NULL) FROM release_plan_schedules;'), 't')
            self.assertEqual(query(target, 'SELECT client_id IS NULL AND unit_id IS NULL AND source_plan_id IS NULL FROM release_plan_service_grants;'), 't')
            self.assertEqual(query(target, 'SELECT delivery_id FROM release_plan_service_deliveries;'), service_delivery_id)
        finally:
            for database in (target, source):
                run('dropdb', '-U', db_user, '--if-exists', database)


if __name__ == '__main__':
    unittest.main()
