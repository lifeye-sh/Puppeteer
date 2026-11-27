# PDR-10 systemd 当前实例日志

日期：2026-11-19；schema 135，能力版本 117。

新增 `GET /api/projects/{id}/service-runs/{runId}/logs`，能力为 `projects.service-logs`。页面在服务发布详情中提供查看、刷新和可关闭的 5 秒自动刷新。

## 查询范围

- 仅允许当前实例对应的最新终态运行；已被升级替换的历史运行、活动发布占用、未知运行和恢复隔离实例均拒绝。
- 查询前后检查当前项目成员、环境运维权限、资产权限、Agent 绑定、实例版本及完整原始回执。查询结果先通过审计再返回；审计失败不返回正文。
- 使用新的 15 秒查询窗口和受认证 TLS Agent 流，不复用部署租约，不接收浏览器提交的服务名、路径、命令或回执。
- Agent 在执行锁内核对最新本地记录、制品、环境文件及受管 unit 定义，读取前后检查服务启动标识和 PID 未变。
- journald 查询同时使用受信 `_SYSTEMD_UNIT` 和 `_SYSTEMD_INVOCATION_ID`，不返回其他服务、系统日志或原始 journal 元数据。stdout 在启动阶段可能保留 root 建立流时的 UID，因此允许当前服务账号或 root 的记录，但二者仍须匹配同一受管 unit 和启动标识。依据 [systemd journal 字段文档](https://www.freedesktop.org/software/systemd/man/latest/systemd.journal-fields.html)。

## 脱敏与边界

新服务定义将 stdout/stderr 送到 journal，并限制每 30 秒最多 1000 条。旧定义默认不采集日志，需通过新发布启用；不会为查询修改旧定义。

Agent 从已校验的私有环境文件加载当前运行环境，在完整日志内替换环境值、去首尾空白值以及常见 URL/Base64 表示，随后过滤控制字符并保留最近最多 4 KiB。空白规范化处理用于避免 journal 去掉行末空格后绕过完整值匹配。二进制/多值消息被隐藏。单次读取最多 101 条、256 KiB，超限拒绝正文；不把截断前的部分秘密返回。

查询日志不写入控制端数据库或审计正文。应用主动拆分、变换或输出未配置的秘密不在自动脱敏保证内；主机 journal 仍是应用原始输出，应按主机日志权限和保留策略管理。本功能不是长期日志归档，也不提供已被替换服务的跨版本日志检索。

## 验证

`verify-services.py` 的真实 PostgreSQL、TLS Agent、systemd 服务验收覆盖固定密钥注入后输出脱敏、审计失败拒绝返回、失败回退后读取原版本、旧运行隔离及恢复隔离。单元测试覆盖编码、截断边界、空白规范化、控制字符、受信字段和非文本记录。

systemd 完整结果在 `.local/pdr/phase1-lab/service-api-checks/verification.json`。

## Windows 当前实例日志

2026-11-24 在 Windows 11 专业版 x64 资产 `work` 上验证。原生 SCM 服务通过 `GET /api/projects/{id}/windows-runs/{runId}/logs` 返回当前服务进程对应的 Application 事件。没有匹配事件时，已授权请求成功返回空正文。Go、Node.js、Python 包装器的目标机验收均从当前实例读到 stdout/stderr，测试参数在结果中已掩盖。API 返回日志前复查环境运维权限、资产权限、实例修订和目标归属，并记录查询审计。协议回归覆盖空、中文及 4 KiB 日志和非规范编码的拒绝。见[Windows SCM 实测](PDR-06-windows-service-runs.md)。
