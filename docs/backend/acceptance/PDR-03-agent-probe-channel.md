# PDR-03 Agent 只读探测通道验收

日期：2026-11-18。分支 `dev`；源码候选 beta0.12，schema 124，能力版本仍为 102。未提交、推送、发布或修改既有运行环境。

## 本批交付

- M05 增加显式 Agent 本机资产绑定。绑定检查当前管理员权限、资产策略及乐观版本，与审计同事务提交；每资产一个绑定。资产版本改变使绑定失效，变更绑定递增连接代次并断开旧连接。`assets.agent_id` 仍只表示转发路径，不能当作本机身份。
- Agent 本地 `probeAssetId` 默认空；启用时必须与管理端绑定一致，握手同时核对登记平台。只使用既有设备凭据认证通道，生产仍须验证服务端 TLS 证书。现有开发用明文连接选项未扩大使用范围，新增端到端用例使用测试 CA 验证的 TLS。
- 新增 `project-probe.v1` 子流。请求限定 `probe.host`，四字节长度前缀在内存分配前限制为 16 KiB，严格校验 JSON、请求范围及连接代次。没有脚本、任意命令、用户路径、目标地址或下载 URL。每连接最多 4 个控制端并行探测；Agent 有 128 项未过期请求的连接内去重缓存。
- 固定只读采集：本机可执行程序的 OS/架构；Linux systemd 运行目录；Windows SCM CONNECT 可访问性和系统 PowerShell 下 IIS 管理模块目录存在性。没有子进程或服务/IIS 写操作。模块存在性、成功回执均不表示部署条件满足。
- 应用内部组合先持久化分发，再发送请求；发送前、等待期间和回执完成时重新检查设备凭据、连接/绑定/资产版本及发起人当前权限。分发后失败调用持领取令牌的 `Interrupt` 记录 unknown、保留资产占用；清理失败仍返回错误并保留记录，不自动重试或伪造失败终态。
- schema 124 仅扩展 M05 的 `agent_gateway_configs`，M19 仍二十张表。完整/控制面备份保留绑定记录；应用恢复隔离撤销设备、清空绑定并递增代次，旧运行按此前规则隔离。

## 验证

| 检查 | 结果 |
|---|---|
| 新通道端到端 | `TestProjectProbeAgentTLSAndBinding`、`TestProjectProbeAgentOptInAndDispatchFailure` 通过（12.332 秒）；真实测试 Agent、TLS WebSocket/yamux、Linux 固定采集和数据库回执入库 |
| 绑定及权限 | 未绑定、错误设备密钥、错误本地资产、重复资产绑定、旧绑定版本、资产版本漂移和旧连接代次均被拒绝；默认不开启探测，旧拨号能力保持 |
| 状态及审计 | 完成运行不重复分发；Agent 拒绝同连接重放；绑定审计故障完整回滚；分发提交后撤销 Agent 导致 unknown 且无回执；错误领取令牌不能中断，未知占用阻止再次排队 |
| 应用恢复 | 实际 `QuarantineRestoredState` 清空探测绑定并撤销设备；此前运行状态隔离测试继续适用 |
| 升级及原始备份恢复 | PostgreSQL 18 从 110 升级到 124，旧 Agent 默认未绑定，绑定字段配对约束有效；完整和控制面恢复保留绑定版本、运行与引用保护（112.425 秒） |
| Windows 本机 | Windows/amd64 原生 projectrunner 测试通过，实际调用只读采集；Windows nt-agent 编译通过。没有运行 Agent 服务或修改 SCM/IIS |
| 报文及本机执行 | framing 限长、截断、重复/未知字段、错误代次、过期请求、错误范围、默认禁用及有界防重放测试通过 |
| 完整项目、Agent 及恢复回归 | `go test ./internal/application -run 'TestProject\|TestR06\|TestR11RestoreQuarantine' -count=1` 通过（452.937 秒），包含旧 SSH/SFTP 转发、连接代次、密钥轮换、安装、真实进程升级/回滚及项目用例 |
| 包测试和静态检查 | projectrunner、agent、connectivity、projectrelease、backup 测试通过；上述五包及 application 的 go vet 通过 |
| 模块登记和链接 | M05 绑定字段唯一所有权、四个新增通道端口和绑定审计事件、M19 二十张表及 Interrupt 端口、相关文档本地链接检查通过 |
| 版本 | beta0.12 / schema 124 / capabilities 102 源码元数据一致，无已发布镜像变更 |

## 复验

在隔离数据库配置 `NT_TEST_DATABASE_URL` 后，从 backend 执行：

```sh
go test ./internal/application -run 'TestProject|TestR06|TestR11RestoreQuarantine' -count=1
go test ./internal/platform/projectrunner ./internal/agent ./internal/modules/connectivity ./internal/modules/projectrelease ./internal/modules/backup -count=1
go vet ./internal/platform/projectrunner ./internal/agent ./internal/modules/connectivity ./internal/modules/projectrelease ./internal/modules/backup ./internal/application
```

定向运行新链路用 `-run TestProjectProbeAgent`。迁移验证将 `PDR_TEST_CONTAINER` 指向 `puppeteer-pdr-dev-` 前缀专用容器，再运行 `python tests/project_release_migration_test.py`。Windows 测试可交叉编译 `go test -c` 后在 Windows 本机运行；编译不等于测试通过。

## 边界和下一步

本批没有管理端绑定 API/页面、用户探测触发入口或周期 worker。Windows Agent CLI 保留既有私有 ACL 安装限制，Windows 采集库通过不等于 Agent 安装和端到端发布已完成。PDR-03 与第一期仍在进行中。

下一步继续绑定设置和探测入口、过期扫描、日志和未知结果核对，并完善 Windows Agent 私有 ACL 安装与服务生命周期。运行时版本、端口/磁盘/权限等完整预检、部署脚本、服务管理和 IIS 发布仍待实现。当前连接代次与内存去重缓存不是持久远端锁，不能复用为有副作用部署的并发保护。

没有前端变化，未重复前端构建或浏览器验收。完整模块文档生成仍因既有 `mail-enabled` 缺少官方默认来源而失败；本批模块所有权及链接另行检查。未运行全仓全部测试。

验收完成后删除本轮专用 PostgreSQL 容器、网络及 Windows 编译检查产物；保留已有服务与构建缓存。
