# PDR-03 Agent 本机资产绑定管理验收

日期：2026-11-18。分支 `dev`，源码候选 beta0.12，schema 124，capabilities 103。没有提交、推送或发布，测试使用独立 PostgreSQL 和浏览器环境。

## 本批功能

“接入管理 → Agent 网关”新增“本机探测绑定”，提供状态查询、资产分页搜索、绑定/重新确认、解除及本地配置说明。能力键为 `agents.probe-binding`；项目探测运行和实际部署入口仍未开放。

新增三个管理路由：

| 方法 | 路径 | 行为 |
|---|---|---|
| GET | `/api/admin/agent-gateways/{id}/probe-binding` | 当前绑定、授权过滤的资产摘要、通道状态和检查时间 |
| GET | `/api/admin/agent-gateways/{id}/probe-binding/assets` | 分页搜索当前授权、启用且符合访问策略的候选资产 |
| PUT | `/api/admin/agent-gateways/{id}/probe-binding` | 密码/MFA 复核后绑定或解除；返回 204，随后刷新读取 |

所有路由要求当前 `identity.manage`。写入沿用 Origin、安全事务、密码检查及 MFA 新口令消费；该权限仍是管理员身份权限，不能通过普通角色授予。绑定必须明确确认资产就是 Agent 本机，提交绑定与资产两个版本。缺省/null 的 assetId 被拒绝，只有明确空字符串表示解除；绑定时需要非空资产的当前版本。

审计与绑定在同一事务提交，成功后才断开 Agent 旧连接；失败回滚且不关闭原连接。资产行锁内复核版本，绑定使用乐观版本更新，重复资产由唯一约束拒绝。已撤销设备禁止非空绑定，但可解除旧绑定释放占用。

状态 ready 仅说明只读探测通道就绪。资产不可访问时隐藏 ID、地址、名称及版本；不返回设备凭据、连接代次或内部请求。候选资产总数是访问策略过滤前的授权清单数量，可能出现空页，界面明确说明。响应使用 `Cache-Control: no-store`。

页面按账号/Agent 隔离缓存，5 秒刷新状态；确认弹窗固定版本，发现并发修改后禁用保存。没有自动提交重试。密码和 MFA 在成功、失败或取消后清空；只展示需要合并的 probeAssetId 片段，不要求上传设备配置全文。保存提醒现有转发会话可能中断，并说明需要维护 Agent 本地配置及重连。

## 验证结果

| 检查 | 结果 |
|---|---|
| 项目与管理入口回归 | application 中 `TestAgentProbeBinding`、`TestProject`、`TestR06AgentChannel`、`TestR06Registration`、`TestR16ManagementRouteAuthorizationMatrix`、`TestR11RestoreQuarantine` 通过（226.544 秒） |
| 最终输入及 MFA 用例 | 补充缺省/null 资产字段校验后，`TestAgentProbeBindingHTTP`（16.23 秒）及 `TestAgentProbeBindingFreshMFA`（11.75 秒）再次通过 |
| 权限与状态 | 无会话、普通用户、错误 Origin、错误密码、失效资产、旧绑定/资产版本和重复资产被拒绝；禁用资产读取隐藏详情；恢复当前资产后正确显示通道 ready |
| 审计与撤销 | 注入审计失败返回平台约定 503，绑定和连接代次回滚，原 Agent 可拨号；撤销后禁止重新绑定但能解除，另一 Agent 随后可占用该资产；审计不含密码、设备密钥或主机地址 |
| MFA | 缺少口令、已消费口令和重复使用成功口令均被拒绝，使用新口令成功 |
| 模块与静态检查 | connectivity、projectrelease、projectrunner 包测试通过；application、connectivity、projectrelease 的 go vet 通过 |
| 前端 | TypeScript 检查和 production Vite 构建通过；保留既有大 chunk 提示 |
| 浏览器 | 独立测试管理员在真实页面完成绑定、重新确认前的并发版本变更阻断、解除与本地配置片段隐藏；必填确认生效，提交后密码清空；视觉检查通过 |
| 版本 | beta0.12 / schema 124 / capabilities 103 元数据一致，未发布容器镜像 |

浏览器首轮发现新增弹窗的表单未挂载警告，已用预挂载表单和清空字段修复；新增 Drawer/Modal 使用当前 mask.closable 参数。旧 Agent 安装组件仍存在 maskClosable 弃用警告，语言初始化仍有既有 zh 提示；未扩大修改范围。

最初新增用例错误使用带 SSH 主机密钥发现的资产夹具，已改为纯资产登记；另修正了把 identity.manage 当可分配角色权限和把审计故障期望为 500 的测试假设。最终用例不通过目标资产地址建立 SSH 连接。

本批没有数据库迁移，未重复上一批 110→124 的原始备份恢复测试；应用恢复隔离已纳入回归。完整模块文档生成仍被既有 `mail-enabled` 缺少官方默认来源阻断；本批模块归属和本地链接单独检查。未运行全仓全部测试。

## 复验与后续

隔离配置 `NT_TEST_DATABASE_URL` 后，在 backend 执行上述命名测试；定向命令为 `go test ./internal/application -run TestAgentProbeBinding -count=1`。前端使用 `npx tsc --noEmit -p tsconfig.app.json` 和 `npx vite build --mode production`。

下一批继续探测运行入口、过期扫描、日志和未知结果核对。Windows Agent 私有 ACL 安装、服务生命周期、运行时版本及完整部署预检仍待实现。绑定入口只管理登记，不自动修改 Agent 本地配置、安装环境或发布应用。

验收后清理专用测试容器、网络、Vite 进程、临时浏览器夹具及本轮构建目录，保留已有服务和构建缓存。
