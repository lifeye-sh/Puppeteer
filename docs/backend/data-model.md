# PostgreSQL 数据模型与一致性

这里定义全业务逻辑模型和关键事务。R01–R04 已生成 31 张表的阶段迁移（含 F00 技术账本），字段范围见 [backend/README.md](../../backend/README.md)；其余模型及后续字段仍待实现。实施时按阶段把约束写成真实 DDL，并用数据库集成测试验证。所有动态类型字段必须有注册表或 schema 校验，不能因为使用 JSONB 就跳过验证。

本文件按数据主题分组，分组不等于模块所有权。124 张表（原 122 张逻辑表 + 迁移技术账本 + R04 主机信任表）的唯一写入模块由 [module-catalog.json](module-catalog.json) 登记，可在[归属索引](module-backlog.md#数据归属索引)查看；跨模块事务遵循[模块开发规划](module-development-plan.md)。

## 存储约定

| 项目 | 约定 |
|---|---|
| 主键 | 服务生成 UUID，HTTP 输出 string；主键不可作为访问凭证 |
| 时间 | 数据库 `timestamptz` 保存 UTC；通常 DTO 输出 Unix 毫秒，字符串时间例外见接口文档 |
| 可变实体 | `id, created_at, updated_at, version bigint`；写入用 version/CAS 或事务锁 |
| 空时间与标识 | 数据库 NULL；DTO 按现有组件转换为 0、空串或缺省，逐字段定义 |
| 状态 | text + CHECK 或服务注册的受限枚举；不能直接接受任意状态 PATCH |
| 密码与令牌 | 登录密码哈希；随机 token 保存摘要；可恢复秘密保存加密 envelope，二者分开 |
| JSONB | 策略快照、供应商设置、协议 attrs、脱敏审计 metadata；关系和核心检索字段不放 JSONB |
| 删除 | 身份/资源先禁用或逻辑删除，审计保留不可变显示快照；外键默认 RESTRICT |
| 分页 | 兼容 current/pageSize 偏移分页；稳定二级排序 id；大审计查询限制时间范围 |
| 组织 | 当前单组织实例，不设置无效的占位 tenant_id |

## 关系概览

```mermaid
erDiagram
    USERS ||--o{ USER_ROLES : has
    ROLES ||--o{ ROLE_PERMISSIONS : grants
    USERS ||--o{ USER_DEPARTMENTS : belongs
    DEPARTMENTS ||--o{ USER_DEPARTMENTS : contains
    USERS ||--o{ AUTH_SESSIONS : authenticates
    RESOURCE_REGISTRY ||--o| ASSETS : extends
    RESOURCE_REGISTRY ||--o| WEBSITES : extends
    RESOURCE_REGISTRY ||--o| DATABASE_ASSETS : extends
    RESOURCE_REGISTRY ||--o{ GRANTS : authorizes
    USERS ||--o{ SESSIONS : opens
    ASSETS ||--o{ SESSIONS : targets
    SESSIONS ||--o{ SESSION_PARTICIPANTS : contains
    SESSIONS ||--o{ RECORDINGS : records
    RECORDINGS ||--o{ RECORDING_SEGMENTS : contains
    ACCESS_REQUESTS ||--o| GRANTS : creates
    CREDENTIALS ||--o{ SECRET_VERSIONS : versions
    DB_WORK_ORDERS ||--o{ WORK_ORDER_EXECUTIONS : executes
    AI_CONVERSATIONS ||--o{ AI_TURNS : contains
    AI_TURNS ||--o{ AI_TOOL_EXECUTIONS : invokes
```

## 身份与认证表

F00 另管理迁移技术账本：

| 表 | 关键字段与约束 |
|---|---|
| migration_history | version integer PK、checksum SHA-256、applied_at；启动事务级 advisory lock，校验和漂移阻止启动 |

| 表 | 关键字段与约束 |
|---|---|
| instance_state | singleton key=1；initialized_at、instance_id、schema_version、auth_epoch（恢复/全局撤销递增）；初始化事务锁定此行 |
| users | username、normalized_username UNIQUE、password_hash、nickname、mail、phone、status、type、force_mfa、password_changed_at；type 是受控系统角色，不允许自改 |
| departments | parent_id FK departments、name、sort、version；同父名称唯一，移动时禁止自身/后代作为父节点 |
| department_closure | ancestor_id、descendant_id、depth；PK(ancestor_id,descendant_id)，含 depth=0 自环记录 |
| user_departments | user_id、department_id；复合 PK，FK 均 RESTRICT |
| roles | name UNIQUE、kind、editable、permissions_editable、deletable；内建角色变更受专用规则限制 |
| user_roles | user_id、role_id；复合 PK |
| permissions | action UNIQUE、http_method、route_pattern、menu_key；随版本迁移注册，不能用户任意创建路径 |
| role_permissions | role_id、permission_id；复合 PK；菜单 DTO 从实际允许 action 派生 |
| auth_sessions | token_hash UNIQUE、user_id、phase、mfa_level、issued_at、idle_expires_at、absolute_expires_at、revoked_at、source_ip、user_agent_hash |
| auth_challenges | challenge_hash UNIQUE、kind、purpose、subject_id、auth_session_id、expires_at、attempts、consumed_at、payload_ciphertext/非秘密校验参数 |
| mfa_factors | user_id、kind、secret_ref、enabled_at；TOTP secret 加密；last_accepted_step 原子更新防重放，恢复码独立存储 |
| mfa_recovery_codes | user_id、factor_id、code_hash、batch_id、created_at、consumed_at；码仅签发时展示，消费使用条件 UPDATE；M01 所有 |
| database_passwords | user_id、name、auth_plugin、verifier_format、verifier_ref、pg_scram_verifier_ref 可空、expires_at、revoked_at、last_used_at；M01 所有，协议 verifier 由 M04 加密保护，不与 API token 摘要混用 |
| webauthn_credentials | credential_id UNIQUE、user_id、public_key、sign_count、aaguid、backup flags、transports、last_used_at |
| user_ssh_keys | user_id、fingerprint、public_key、name、last_used_at；UNIQUE(user_id,fingerprint) |
| user_client_certs | user_id、serial UNIQUE、fingerprint UNIQUE、not_before、not_after、revoked_at、last_used_at |
| api_tokens | token_hash UNIQUE、prefix、user_id、name、kind、scope、expires_at、revoked_at、last_used_at；不存完整可用 token |
| login_locks | normalized_subject、source_ip、window_start、failures、locked_until；按策略支持用户与来源维度 |
| user_preferences | user_id PK、access_settings JSONB、ai_preferences JSONB、notification_preferences JSONB；schema 分开校验 |

auth_sessions 索引 `(user_id,revoked_at)`、`(absolute_expires_at)`；挑战清理按 expires_at；登录失败日志不能用用户输入原文无限增长 key，需限长、规范化及限流。

## 外部身份和授权服务器

| 表 | 关键字段与约束 |
|---|---|
| identity_providers | kind、name、enabled、issuer、config JSONB、secret_ref、revision |
| external_identities | provider_id、issuer、subject、user_id、profile_snapshot；UNIQUE(provider_id,issuer,subject) |
| oauth_clients | client_id UNIQUE、secret_hash、redirect_uris、grant_types、scopes、status、access_mode、skip_consent |
| oauth_client_bindings | client_id、user_id 或 department_id；CHECK 恰好一种主体 |
| oauth_authorizations | user_id、client_id、scopes、consented_at、revoked_at；同用户客户端按 scope 版本记录 |
| oauth_auth_codes | code_hash UNIQUE、client_id、user_id、redirect_uri、pkce_challenge、nonce、scope、expires_at、used_at |
| oauth_refresh_tokens | token_hash UNIQUE、family_id、parent_id、user_id、client_id、scope、expires_at、used_at、revoked_at；重用吊销整 family |
| signing_keys | kid UNIQUE、algorithm、public_key、secret_ref、active_from、retire_after；签名私钥独立加密 |

授权码和 refresh token 的消费用 UPDATE WHERE used_at IS NULL RETURNING，不能“先查再改”。OIDC 登录事务的 state/nonce/PKCE verifier 属于 auth_challenges，不放浏览器可篡改的 redirect 参数中。

## 资源、秘密与连接配置

| 表 | 关键字段与约束 |
|---|---|
| resource_registry | id、kind CHECK(asset/website/database/group)、display_name、enabled、deleted_at；为跨类型授权提供真实 FK |
| resource_groups | id FK registry、resource_kind、parent_id、name、sort、default_dial_plan_id；父子类型一致 |
| resource_group_closure | ancestor_id、descendant_id、depth；PK 两端；更新树和 closure 在同事务 |
| assets | id FK registry、protocol、alias、host、port CHECK 1..65535、account_type、username、credential_id、inline_secret_ref、group_id、dial_plan_id、attrs、status、last_access_at |
| database_assets | id FK registry、engine、host、port、database_name、username、credential_id/secret_ref、dial_plan_id、attrs |
| websites | id FK registry、ascii_domain、entrance、target_url、origin_host_mode、dial_plan_id、certificate_id、public_policy、rewrite_rules、secret_ref、access_log_enabled；ascii_domain 唯一且不等于管理 SelfDomain |
| resource_tags | resource_id、tag；PK(resource_id,tag)，tag 长度限制；tag 索引用于过滤 |
| credentials | id、name、kind、username、active_version_id、version；资产引用凭据，不复制明文 |
| secret_versions | id、credential_id 可空、purpose、ciphertext、nonce、wrapped_dek、kek_id、algorithm、aad_version、created_at、retired_at；不可原地覆盖密文 |
| secret_access_events | actor、secret_version_id、purpose、resource_id、request_id、timestamp；不含明文 |
| ssh_known_hosts | asset_id PK、host、port、public_key、fingerprint、version、trusted_by、trusted_at；R04 人工核对的主机信任，端点/版本变化使旧租约失效 |
| dial_plans | id、mode、proxy_id、revision、source_group_id；不可变快照或版本化替换 |
| dial_plan_hops | plan_id、position、gateway_id；PK(plan_id,position)，完整编译后发布 |
| gateways | id、kind CHECK(ssh/agent/group)、name、enabled、revision |
| ssh_gateway_configs | gateway_id FK、host、port、username、credential_id、source_asset_id、host_key_fingerprint |
| agent_gateway_configs | gateway_id FK、device_id UNIQUE、cert_serial 可空、credential_hash、credential_version、previous_credential_hash、previous_expires_at、connection_epoch、protocol_version、version、os、arch、last_heartbeat_at、revoked_at、network_scope；设备API Key摘要与会话epoch见D02；schema 124 新增 probe_asset_id FK、probe_asset_version、probe_binding_version，M05 所有；显式本机探测绑定不复用 assets.agent_id 转发路径，资产版本变化失效，恢复隔离清空绑定并递增代次 |
| agent_registration_tokens | token_hash UNIQUE、expires_at、max_uses、used_count、allowed_network_scope、revoked_at |
| gateway_group_members | group_gateway_id、member_gateway_id、priority、enabled；PK 两端，禁止 group 环 |
| gateway_group_configs | gateway_id PK、selection_mode CHECK(priority/latency/random) |
| network_proxies | protocol、host、port、username、secret_ref、description |
| node_registry | node_id、role、endpoint、protocol_version、capabilities、capacity、draining、last_seen_at、lease_until |

同一 registry ID 必须只有一个符合 kind 的实体子表记录。创建/删除由 ResourceService 的事务完成；DDL 用 FK 和受控函数/约束触发器保证跨表 kind 一致，普通应用角色禁止绕开写入口。组 ID 同样登记，避免多态 resource_id 没有外键。

凭据内联与引用允许模式由 account_type 决定，CHECK/Service 校验冲突。删除资源保留 registry tombstone，旧审计快照不依赖当前名称。属性和分组变更提高 revision，用于会话重校验。

## 授权与审批

| 表 | 关键字段与约束 |
|---|---|
| grants | user_id 或 department_id、resource_id FK registry、valid_from、expires_at、strategy_id、command_filter_id、source_request_id、revoked_at、revision；主体恰一，expires_at>valid_from |
| strategies | name、upload、download、delete、rename、edit、copy、paste、create_dir、create_file；所有 bool 有明确默认 false |
| command_filters | name、default_action、enabled、revision |
| command_filter_rules | filter_id、priority、match_type、pattern、action、enabled、remark；正则编译/复杂度限制 |
| policy_groups | name、mode CHECK(whitelist/blacklist)、enabled、revision |
| policy_rules | group_id、priority、enabled、action、expires_at、ip_group、time_periods、countries、provinces、cities |
| policy_rule_ip_sets | rule_id、ip_set_id；复合 PK |
| policy_bindings | group_id、user_id 或 department_id；主体恰一，各维度独立部分唯一索引 |
| ip_sets | name、source_type、source_url、secret_headers_ref、rules、refresh_minutes、content_hash、last_synced_at、last_sync_error、enabled |
| approval_scopes | department_id、resource_id；复合 PK；定义可申请资源，不能代替实际访问 grant |
| access_requests | request_no UNIQUE、requester_id、resource_id、reason、status、requested_start_at、duration_minutes、approver_id、approved_start_at、approved_duration、grant_id、closed_reason、version |
| db_work_orders | requester_id、asset_id、database_name、sql_ciphertext/受控正文、sql_hash、request_reason、status、approver_id、approved_at、version |
| work_order_executions | work_order_id、attempt、state、execution_key UNIQUE、target_transaction_ref、rows_affected、error、started_at、finished_at；非确认失败不得创建第二次执行 |

grants 的 source_request_id 非空唯一，确保同一申请只创建一次授权。重复永久授权使用以 user/department 分开的部分唯一索引；过期历史不能依赖含 now() 的动态索引谓词，采用有效状态字段加事务更新或在写入时锁定逻辑授权键。

授权检索索引 `(user_id,resource_id)`、`(department_id,resource_id)`、`(resource_id,revoked_at)`；策略规则 `(group_id,enabled,priority,id)`；审批 `(status,created_at DESC,id)`、`(requester_id,created_at DESC,id)`。

审批核心事务示意：

```sql
BEGIN;
SELECT * FROM access_requests WHERE id = $1 FOR UPDATE;
-- 应用层在事务内确认 pending，校验审批者范围及申请人现有权限。
-- 同时锁定用于判断范围/策略 revision 的必要记录，或提交前检查 revision。
INSERT INTO grants (...) VALUES (...); -- source_request_id UNIQUE
UPDATE access_requests
SET status = 'approved', grant_id = $2, version = version + 1
WHERE id = $1 AND status = 'pending';
INSERT INTO audit_operations (...) VALUES (...);
INSERT INTO outbox_events (...) VALUES (...);
COMMIT;
```

省略号表示待迁移定义的完整列，这段是事务边界说明，不是可直接执行的迁移。reject/cancel 用相同锁顺序。grant 撤销和 request 取消必须原子提交。

## 会话、文件与审计

| 表 | 关键字段与约束 |
|---|---|
| sessions | user_id、asset_id、protocol、access_mode、state、node_id、lease_epoch、lease_until、reservation_expires_at、auth_session_id、policy_revision、policy_snapshot、display_snapshot、connected_at、disconnected_at、close_reason、version |
| session_grant_sources | session_id、grant_id、grant_revision；记录授权来源，撤销时定位受影响会话 |
| session_participants | session_id、user_id 可空、share_id 可空、role、connection_id UNIQUE、joined_at、left_at、source_ip；anonymous share 与正式用户区分 |
| session_shares | session_id、token_hash UNIQUE、passcode_hash、expires_at、readonly、max_participants、created_by、revoked_at、revision |
| client_tickets | token_hash UNIQUE、kind、user_id、resource_id、session_id、expires_at、consumed_at、issued_auth_session_id、auth_epoch、entry、policy_revision；RDP 票据与其他 kind 隔离；ticket ID + secret 摘要，默认 300 秒，解析成功原子消费；数据库专用密码另表 |
| filesystem_mounts | id、session_id 可空、storage_id 可空、owner_id、node_id、root_path、policy_snapshot、expires_at；挂载种类决定字段约束 |
| upload_tasks | id、mount_id、owner_id、directory、filename、target_path、state、expected_size、received_bytes、written_bytes、temp_key、sha256、error、deadline、version |
| storages | name、owner_id、is_shared、is_default、limit_bytes、used_bytes、reserved_bytes、root_key；默认项按适用范围唯一 |
| storage_acl | storage_id、user_id/department_id、capabilities；主体恰一 |
| snippets | owner_id 可空、scope、name、content、description；系统与个人脚本分开授权 |
| recordings | session_id、kind CHECK(terminal/guacamole/video)、storage_type、object_key、status、size、sha256、convert_state、upload_state、error、retention_until、legal_hold |
| recording_segments | recording_id、sequence、object_key、size、sha256、start_offset_ms、end_offset_ms、uploaded_at；PK(recording_id,sequence) |
| audit_logins | occurred_at、actor_id 可空、account_snapshot、source_ip、method、result、reason_code、trace_id |
| audit_operations | occurred_at、actor_id、action、resource_type/id、before_redacted、after_redacted、result、trace_id、request_id |
| asset_access_logs | occurred_at、actor_id 可空、resource_id、session_id 可空、access_mode、source_ip、result、reason_code、policy_revision、trace_id、display_snapshot；M08 所有，建连前失败也记入 |
| audit_commands | occurred_at、session_id、actor_id、command、risk、result_ref、exit_code、duration_ms、source_type |
| audit_files | occurred_at、mount_id、session_id、actor_id、action、path、bytes、result、trace_id |
| database_sql_logs | occurred_at、db_connection_id、asset_id、actor_id、database_name、statement_hash、sql_redacted、protected_sql_ref、source_type(proxy/work_order)、work_order_id 可空、client_ip、duration_ms、rows、result |
| website_access_logs | occurred_at、website_id、actor_id 可空、request_id、method、path_redacted、status、duration_ms、bytes_in/out、source_ip |

会话在线查询用 `(state,node_id)` 与 `(user_id,state)`；历史 `(disconnected_at DESC,id)`；录屏 `(session_id,kind)`；任务 `(owner_id,mount_id,created_at)`。按日/月分区的大审计表，其 PK/唯一约束须包含分区键；不能在 PostgreSQL 分区表上假定 id 单列全局唯一约束自动成立。

审计事件若有全局去重需求，另建小型 `audit_event_receipts(event_id PK, occurred_at)`，在同一事务写 receipt 和分区事件，保留时同步清理。热点排序索引使用 B-tree，纯时间扫描可用 BRIN；是否分区以真实数据量决定，首版不为几十条记录建立数百分区。

录屏文件键只用内部 ID，不用用户文件名或任意 URL。会话引用已删除用户/资产时读取 display_snapshot，不能把历史主体名称改成新的同名用户。

## 网站、数据库和证书扩展

| 表 | 关键字段与约束 |
|---|---|
| website_temp_allows | website_id、normalized_ip、granted_by、expires_at、max_expires_at；UNIQUE(website_id,normalized_ip) |
| website_access_sessions | token_hash、website_id、actor_id 可空、public_grant_revision、expires_at、revoked_at；与控制台会话分开 |
| db_connections | id、actor_id、asset_id、node_id、state、auth_method、opened_at、closed_at、policy_revision |
| certificates | name、common_name、chain_pem、公钥指纹、secret_ref、not_before、not_after、issuer、kind、is_default、issued_status |
| certificate_orders | certificate_id、acme_order_url、challenge_state、job_id、attempt、error、started_at、finished_at |
| dns_providers | name、provider_type、public_config、secret_ref |
| certificate_dns_bindings | certificate_id、dns_provider_id；复合 PK |
| certificate_revocations | serial UNIQUE、revoked_at、reason、issuer_key_id |

网站域名用 IDNA 规范化并保留展示值。活动入口 `(ascii_domain, entrance)` 唯一。证书默认项采用 `UNIQUE ... WHERE is_default AND active` 的实际状态谓词，切换在一个事务中完成。

## 任务、运维、通知与 AI

| 表 | 关键字段与约束 |
|---|---|
| schedules | name、kind、cron、timezone、payload_ref、enabled、overlap_policy、misfire_policy、next_run_at |
| scheduled_runs | schedule_id、scheduled_for、job_id；UNIQUE(schedule_id,scheduled_for) |
| jobs | kind、payload、idempotency_key、state、available_at、attempts、max_attempts、owner_id、lease_until、lease_epoch、cancel_requested、result_ref、error |
| job_runs | job_id、attempt、node_id、started_at、finished_at、result、error；UNIQUE(job_id,attempt) |
| outbox_events | event_id PK、aggregate_type/id、aggregate_version、event_type、payload、occurred_at、published_at |
| event_deliveries | event_id、consumer、state、next_attempt_at、attempts、lease_until；PK(event_id,consumer) |
| idempotency_records | actor_id、route_id、idempotency_key、request_hash、state、response_status、resource_id、response_redacted、expires_at；PK(actor_id,route_id,idempotency_key) |
| rotation_policies | name、scope_type、schedule_id、rotate_type、password_rules、keep_old_key、enabled |
| rotation_policy_targets | policy_id、resource_id/credential_id；按 scope_type 校验且实体 FK |
| rotation_runs | policy_id、credential_id、trigger、initiator_id、state、candidate_version_id、started_at、finished_at |
| rotation_targets | run_id、asset_id、old_version_id、candidate_version_id、state、error；PK(run_id,asset_id) |
| settings | key PK、typed_value JSONB、secret_ref 可空、revision、updated_by；类型由注册表定义 |
| settings_revisions | revision PK、changed_keys、actor_id、created_at、status |
| settings_node_acks | revision、node_id、status、error；PK(revision,node_id) |
| backup_files | name UNIQUE、object_key、size、checksum、app_version、schema_version、db_version、includes、excludes、created_at |
| backup_tasks | job_id UNIQUE、type、source、file_id、status、started_at、finished_at、message |
| geodata_versions | content_hash UNIQUE、object_key、build_time、active、verified_at；active 部分唯一 |
| monitor_rules | id、metric、agent_id、threshold、recovery、hold_seconds、enabled、version、pending_at、firing、sample_state、checked_at、deleted_at |
| system_events | id、rule_id、rule_name、metric、kind(firing/recovered/cancelled)、value、created_at、acknowledged_at、acknowledged_by |
| notification_channels | type UNIQUE、enabled、public_config、secret_ref、revision |
| notification_bindings | user_id、channel_id、address、verified_at、enabled；PK(user_id,channel_id) |
| notification_rules | name、events、conditions、channels、target_mode、recipient_ids、quiet_minutes、enabled |
| notification_deliveries | event_id、rule_id、channel_id、recipient_key、state、attempts、next_retry_at、sent_at、redacted_response；组合 UNIQUE |
| ai_profiles | name、api_type、base_url、secret_ref、models、limits、request_options、enabled |
| ai_conversations | user_id、scope_type、title、model、active_branch、schema_version、created_at、updated_at |
| ai_messages | conversation_id、branch_id、sequence、role、content_ref、client_message_id、created_at；用户消息的 (conversation_id,client_message_id) 部分唯一 |
| ai_turns | conversation_id、branch_id、trigger_message_id、state、model、usage、cancel_requested、version；每会话至多一个活动轮次 |
| ai_events | conversation_id、sequence、turn_id、event_type、payload、created_at；PK(conversation_id,sequence) |
| ai_tool_executions | execution_id PK、turn_id、tool_name、arguments_hash、arguments_redacted、target_resource_id、state、approval_id、execution_key UNIQUE、result_ref |
| ai_tool_approvals | execution_id、actor_id、decision、arguments_hash、target_revision、expires_at、reason、created_at；决定不可静默覆盖 |
| ai_usage_ledger | turn_id、provider_request_id、input/output/cache tokens、estimated_cost、currency、price_revision；计费重试可去重 |
| entitlement_licenses | schema70：revision PK、instance_id、license_id、token、digest、actor_id、created_at；应用仅追加历史，普通 API 不返回 token；公钥不存入业务表 |
| entitlement_head | schema70：singleton=1、revision FK；导入按当前 revision 锁定更新；local 模式读取只读部署文件，不读取此表覆盖本地模式 |
| branding | singleton key、system_name、copyright、version、logo_id、links |
| logo_assets | id、object_key、mime、size、sha256、created_by |

这些表可按阶段分多次迁移，不要求首个迭代全部创建。API 对外的 SystemEvent、RotationLog 等可以由这些核心记录投影，不应再维护一份含义相同但不一致的影子状态。

## 任务领取与幂等

以下为列名已定义的任务领取示例；参数分别为节点、领取上限和租约秒数。执行本身必须在事务提交之后，不持有数据库行锁等待外部系统：

```sql
WITH picked AS (
  SELECT id FROM jobs
  WHERE state = 'pending' AND available_at <= now()
  ORDER BY available_at, id
  FOR UPDATE SKIP LOCKED
  LIMIT $2
)
UPDATE jobs j
SET state = 'running', owner_id = $1,
    lease_until = now() + ($3 * interval '1 second'),
    lease_epoch = j.lease_epoch + 1,
    attempts = j.attempts + 1
FROM picked WHERE j.id = picked.id
RETURNING j.*;
```

完成更新必须带 `id + owner_id + lease_epoch + state=running`，防止失去租约的 Worker 覆盖新结果。Heartbeat 不能无限续租已 cancel 的任务。Sweeper 根据任务类型处理超时：通知/对象上传等安全幂等任务回 pending；远程 SQL/命令/轮换结果不明的任务置 needs_reconcile，不自动回 pending。

`SKIP LOCKED` 用于队列竞争，不能用于授权读取，因为它会跳过锁定记录并产生不完整视图。[PostgreSQL SELECT 文档](https://www.postgresql.org/docs/current/sql-select.html) 说明了相关语义。

HTTP 幂等记录采用 `(actor_id, route_id, idempotency_key)` 唯一，保存请求 hash、状态码、资源 ID、脱敏响应和截止时间。同键不同正文返回 409；不要为了幂等保存含明文密钥的响应。前端未发送 Key 的调用不能声称具备自动去重，审批和票据消费另以业务唯一约束保证。

## 保留、恢复和迁移

初始建议值为设计默认：挑战 5 分钟、连接预约 30 秒、短期客户端票据 60 秒、审计 180 天、录屏 30 天、失败 job 30 天。每种数据必须单独可配置；这些值不是现有产品承诺。

清理顺序：检查保留/法律保留 → 记录删除意图 → 删除对象并确认 → 清理片段和元数据 → 留下必要删除审计。定期反向扫描孤立对象、缺失对象和未完成上传。数据库备份与对象生命周期策略必须协调，避免数据库恢复到仍引用已过早删除的录屏。

备份恢复需包含 schema migration 版本和密钥引用。上线前验证空库迁移、上一版本升级、迁移锁、失败恢复和真实备份恢复。数据库 schema 回退不能靠盲目执行 down migration 删除生产数据，优先兼容前滚修复。

## 项目发布增量模型

| 表 | 所有者 | 约束与用途 |
|---|---|---|
| release_projects | M19 projectrelease | schema 111；owner_id + slug 唯一；版本检查；归档不删除数据；用户和管理员均按所有者隔离 |
| release_components | M19 projectrelease | schema 112；项目内标识唯一；应用类型与运行时；被部署单元引用时限制删除和不兼容修改 |
| release_environments | M19 projectrelease | schema 112；项目内标识唯一；开发/测试/预发布/生产分类；引用删除保护 |
| release_units | M19 projectrelease | schema 112；组件与环境的复合外键强制同项目；目标 OS/架构/运行方式；仅部署定义 |
| release_units.runtime_config | M19 projectrelease | schema 116；可空 JSONB 运行配置，复用部署单元版本；启动程序/参数/工作目录/超时及目标机本地健康检查定义 |
| release_units.artifact_id | M19 projectrelease | schema 118；可空固定制品引用；复合外键要求同项目/组件/声明平台；引用中制品不能删除；与单元版本、项目版本和审计原子更新 |
| release_unit_targets | M19 projectrelease | schema 113；部署单元与资产的唯一关联；复合外键限定同项目；资产本体仍由 M03 管理；部署单元删除时清理关联 |
| release_project_members | M19 projectrelease | schema 114；项目与用户唯一关联；maintainer/viewer；所有者保留在项目表；变更递增项目版本并使用父项目锁 |
| release_project_secrets | M19 projectrelease | schema 115；项目内名称唯一；最新版本元数据；仅所有者可创建、轮换和删除 |
| release_project_secret_versions | M19 projectrelease | schema 115；追加加密版本；AES-GCM + VaultKey，AAD 绑定项目、密钥和版本；不存在明文读取 API |
| release_environment_variables | M19 projectrelease | schema 115；环境内大写变量名唯一；普通值与固定版本密钥引用互斥；复合外键阻断跨项目引用；环境删除时清理变量；被引用密钥禁止删除 |
| release_artifacts | M19 projectrelease | schema 117；同组件/版本/声明平台唯一；组件复合外键限定同项目；SHA-256、大小和条目数；不提供内容覆盖接口 |
| release_artifacts.platform_report | M19 projectrelease | schema 119；可空 JSONB 检查报告，旧数据为未检查；有限 PE/ELF 头证据，报告不代表原始内容仍完整或资产就绪 |
| release_artifact_chunks | M19 projectrelease | schema 117；制品 ID 与分块序号为主键；每块最多 1 MiB；删除制品时级联清理；完整备份包含，控制面备份排除内容 |
| release_versions | M19 projectrelease | schema 120；项目内组合名不区分大小写唯一；不可变定义、清单 SHA-256 和创建时间；完整及控制面备份保留 |
| release_version_items | M19 projectrelease | schema 120；组合内组件/OS/架构唯一；复合外键固定同项目制品 ID、组件、平台和 SHA-256；阻止删除或改写被引用制品；删除组合时级联清理条目 |
| release_plans | M19 projectrelease | schema 121；单部署单元的不可变 draft 定义；固定版本组合与摘要、组件/环境引用、JSONB 配置快照及 SHA-256；项目内标识不区分大小写唯一；不代表准入或执行 |
| release_plan_targets | M19 projectrelease | schema 121；固定资产 ID 引用，保护资产不被删除；按当前资产授权展示信息，计划删除时清理自身引用 |
| release_plan_secret_refs | M19 projectrelease | schema 121；保护快照使用的固定密钥版本，阻止删除；无密钥明文，计划删除时清理引用 |
| release_preflight_reports | M19 projectrelease | schema 122；绑定计划/项目/快照摘要；记录检查人、项目版本、时间和限量 JSONB 证据；每计划最近 10 份、参考时效 5 分钟；删除计划时级联清理；不授予部署权 |
| release_probe_runs | M19 projectrelease | schema 123；内部单资产探测运行；绑定计划/项目/快照摘要及发起人；项目+发起人+幂等 UUID 唯一；保留历史并阻止删除所用计划；每项目上限 1000 条 |
| release_probe_steps | M19 projectrelease | schema 123；每运行一个步骤；固定计划资产；部分唯一索引令 queued/running/unknown 跨项目独占资产；持久化请求、摘要、领取令牌、时限、回执和结果；schema 125 新增 queued/running 上的 (project_id,run_id) 部分索引用于键集过期扫描；unknown 不参与扫描；schema 126 新增 reconciled_at、reconciled_by 和 reconciliation_note，未核对的 unknown 继续独占资产，人工核对后解除其占用但保留原始结果。约束要求未知状态、只读操作、截止时间已过及完整核对信息；不是远端执行锁 |
| release_probe_events | M19 projectrelease | schema 123；追加状态事件，与步骤变化及操作审计原子提交；schema 126 包含未知状态人工解除事件；详情按数据库事件序号读取，向客户端仅提供运行内顺序，校验有界事件链和当前状态；无命令、变量、密钥和资产地址；不自动清理运行历史 |

项目配置、制品、版本组合、单元计划快照及内部只读探测运行已迁移；远端通道、完整预检、审批和部署执行模型尚未完成。详见 [PDR 开发计划](../CROSS-PLATFORM-PROJECT-RELEASE-CENTER-IMPLEMENTATION-PLAN.md)。

## 使用文档补充约束

- 主机别名使用 `^[A-Za-z][A-Za-z0-9_-]*$`；非空别名在实例内唯一。名称回退只允许唯一已授权匹配；重名不靠数据库排序取第一条。
- 数据库名称作为原生路由输入有歧义时拒绝；新建/改名预检查代理兼容性。`database_passwords` 对外适配个人中心 `type=database` 令牌视图；MySQL 采用 TLS 上 caching_sha2_password 完整认证，以 Argon2id PHC 验证个人数据库密码；PG扩展另存SCRAM verifier，详见 [D07](implementation/database-auth.md)，不使用API token摘要校验scramble。
- `website_temp_allows` 记录 website_id、source_ip、issued_by、expires_at、absolute_expires_at、auto_renew、revoked_at、last_access_at；续期条件更新，不能让撤销记录复活。分享链接 token 与激活后的 IP 允许记录分开，激活次数与复用规则在 API 契约中确定。
- `sessions` 增加入口能力快照 capability_snapshot，能力来自实际适配器与策略交集。策略变化重新评估，不把历史快照当永久授权。
- `assets.attrs` 按 SSH/RDP/VNC/Telnet 分 schema，禁止无约束透传到 guacd；RemoteApp、PDU、环境变量和 WOL 参数分别校验。
- `storages.limit_bytes` 为权威配额，UI 的 GB 与系统属性的 Byte 在适配层转换；预留/已用计数覆盖浏览器上传和驱动器写入。
- `backup_files` 清单记录 format_version、server_major、client_major、schema_version、CA/KEK 依赖、included/excluded 对象和校验值；`backup_tasks` 区分备份、复制和恢复状态。官方 .ntbak 格式互通尚未确认。
- 设置仍由 M18 唯一写入，103 个 property 键的业务校验 owner 见 [属性目录](system-property-catalog.md)；不能按业务 owner 另建一份独立配置真相。

### 发布计划审批（PDR）

| 表 | 所有者 | 说明 |
|---|---|---|
| release_plan_reviews | projectrelease | 固定摘要审批、独立审批人、有效期与幂等键；历史记录保护关联计划 |

`release_plan_reviews` 由 projectrelease 拥有，绑定固定计划摘要、项目版本、申请人、独立审批人、有效期及幂等键；决定与审计同事务。审批记录保留后禁止删除其计划。执行时必须重新核验申请人与审批人的环境权限和资产授权。

| 表 | 所有者 | 说明 |
|---|---|---|
| release_file_instances | projectrelease | 单元与资产上的文件版本、执行租约和恢复隔离 |
| release_file_runs | projectrelease | 固定计划与审批引用、幂等执行、资产互斥及回执 |
| release_file_events | projectrelease | 文件运行状态历史；不记录脚本或凭据 |
| release_service_instances | projectrelease | 托管服务实例、运行账号与目录授权摘要、当前健康制品、服务定义摘要及恢复隔离 |
| release_service_runs | projectrelease | 固定计划的服务发布任务、租约、经过校验的步骤回执和失败回退结果 |
| release_service_events | projectrelease | 服务发布状态历史；与实例更新、任务结果及审计在同一事务提交 |
| release_windows_runs | projectrelease | Windows 服务发布意图、准备摘要和运行回执，按项目、计划和目标资产关联 |
| release_file_operations | projectrelease | IIS 与 Compose 实例启停、重启和到期核实记录 |
| release_host_preparations | projectrelease | 主机共享准备计划、审批和执行结果 |
| release_windows_operations | projectrelease | Windows 实例启停及重启的租约、发起人、幂等键与回执 |
| release_template_versions | projectrelease | 部署单元的受管模板版本与固定配置摘要 |
| release_service_operations | projectrelease | 当前受管服务的启动、停止和重启操作；独立操作序号、租约、终态回执与跨模式资产互斥 |
| release_service_operation_events | projectrelease | 服务运维操作状态历史；与操作结果、实例操作序号和审计一起提交 |
| release_asset_reservations | projectrelease | 文件与服务发布共用的资产互斥占用；结果未知时保留 |

| release_sources | projectrelease | 项目固定来源、组件、端点、任务及版本化凭据引用 |
| release_source_imports | projectrelease | 固定构建导入、幂等键、摘要与制品来源追溯 |
| release_build_runs | projectrelease | Jenkins 构建意图、队列/构建关联、取消请求及恢复隔离 |

schema 133 的 release_plans 增加文件制品回退来源、申请人、幂等键与原部署单元版本；来源运行通过复合外键限定同项目。只记录新计划的来源，不修改历史运行或继承其审批。

schema 148 在 `release_plans` 中保存晋级来源计划和该计划各目标成功运行的 ID。可延迟的同项目外键保证恢复后仍能追溯源计划，唯一索引按源计划、目标单元与目标快照摘要防止重复晋级。

schema 145 的 `release_plans.windows_rollback_run_id` 通过同项目复合外键引用历史 Windows 服务运行，`windows_rollback_revision` 固定用户复核时的最新实例修订。Linux 与 Windows 服务回退共用项目、申请人、幂等键唯一约束和原单元版本，一份计划仅可引用一种服务回退来源。Windows 回退提交和发布前分别校验资产、作用域与实例修订。

schema 149 新增 `release_plan_hooks` 与 `release_plan_hook_deliveries`，由 projectrelease 管理。前者绑定项目所有者、源计划、生产单元快照摘要和密钥版本。启用的规则保护上述引用，停用后可清理无其他引用的对象。后者以规则 ID 和事件 UUID 为主键，保存请求体摘要和草案 ID。草案删除后仍保留事件回执。完整及控制面备份均包含这两张表，应用恢复隔离时停用所有规则。

schema 150 的 `release_plan_schedules` 由 projectrelease 管理。预约保存创建人、登记时的来源 IP、请求幂等键、来源计划、生产单元、目标快照摘要、预约及截止时刻。待触发预约保护来源与目标引用，同一项目内一个来源和目标组合同时只允许一条待触发预约。终态记录保存处理时间、结果原因及生成的草案引用。删除草案后仍保留预约历史。应用恢复隔离时统一取消待触发预约，并标记原因为 `restored`。

schema 151 的 `release_plan_service_grants` 关联现有 OAuth 客户端、委托人、项目、来源与目标，固定生产快照摘要。项目模块按授权记录 `release_plan_service_deliveries`，以授权 ID 和请求 UUID 为主键。草案删除后保留已消费记录，应用恢复隔离撤销启用中的授权。OAuth 身份、密钥和令牌仍由 identity 管理。
