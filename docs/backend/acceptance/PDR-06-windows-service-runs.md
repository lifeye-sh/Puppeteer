# Windows 服务发布运行

计划详情的「Windows 服务计划检查」按所选资产读取当前 Agent 公告。配置匹配后，选择需要的审批，点击「发布到所选资产」。运行列表每五秒更新，显示准备、切换、健康结果和允许的恢复操作。对应能力为 `projects.windows-service-runs`。

## 单元和部署入口

在已绑定资产的 Windows Agent 机器配置中使用 `windowsServiceUnits`。私有工作目录、发布目录、项目、单元、资产、Agent ID、服务 SID 和低权限服务账号由目标机管理员预置。仅能在 `allowServiceExecution` 开启并与计划匹配的单元发布。应用服务名为 `nt-pdr-<单元 UUID>-<名称>`。单元支持 LocalService 和 NetworkService，手动启动，显示名为 `Next Terminal <名称>`，启动超时 30 秒，停止超时 10 秒。

| 模式 | 目标机配置 | 计划和制品 |
| --- | --- | --- |
| 包装器 | 原有 `wrapperExecutable`、`wrapperSha256`，本地提供匹配的 `--wrapper-file` | 配置「包装器」，程序和工作目录位于声明的发布根目录内。解释器随 ZIP 提供。固定环境变量和密钥版本通过已认证的 Agent 连接交付，应用读取单元 ACL 保护的配置文件。 |
| 原生 SCM | 填写 `scope.nativeExecutable`，例如 `bin/orders.exe`，及 `scope.nativeWorkingDirectory`，例如 `C:\Windows\System32`。包装器路径和摘要留空。纯原生单元预置可省略 `--wrapper-file`。 | 选择「原生服务」，入口为声明发布根目录下的同一个文件，工作目录填目标机实际 Windows 系统目录。需要支持 SCM 的同架构 Windows 控制台 PE 服务。原生服务继承 SCM 的服务环境，计划中的自定义环境变量会阻断发布。 |

项目维护者可查看配置和计划。运行要求环境发布权、当前资产访问权，以及生产策略所要求的独立审批。传输过程中持续复核账号、项目、审批、目标绑定、租约、远端连接和占用。Agent 在接触服务之前验证 ZIP、入口、运行账号、发布目录和本地日志。

## 接口与故障恢复

- `POST /api/projects/{id}/plans/{planId}/windows-runs` 接收 `assetId`、`snapshotSha256`、`idempotencyKey` 和可选审批 ID `reviewId`。先在同一事务持久化运行、审计、跨模式独占和递增租约，再交付制品。返回运行 ID。相同幂等请求只返回历史 ID。
- `GET` 同路径支持 `page` 页码，每页 25 条。无权访问资产时隐藏其身份和执行细节。
- `POST /api/projects/{id}/windows-runs/{runId}/cancel` 由发起人请求停止。发送后的运行进入结果未知，保留独占。
- `POST /api/projects/{id}/windows-runs/{runId}/reconcile` 在原租约结束后由具有环境运维权和资产访问权的成员发起。准备阶段使用带严格绑定的远端终止证明。已进入执行阶段的运行先查询历史终态，必要时核实实际服务。核实中断会保留中断证据。处于未知状态时禁发后继运行。
- 确认终态后在同一事务推进实例修订、保存回执、释放占用、写入审计与通知。恢复备份会隔离实例。旧任务和审批不会自动重发。

## 服务运维与输出

在当前已核实的发布行点击“查询服务状态”，Agent 在单元执行锁内重新读取 SCM 状态、进程 ID、健康检查、服务身份和制品完整性。查询仅在当前服务修订且资产没有活动任务时开放，输出标有实际检查时间。

“管理服务”支持启动、停止、重启和操作历史。需要环境运维权和当前资产访问权。每个请求带幂等键，控制面先提交操作、审计、租约与跨模式资产占用，再执行 SCM 调用。Agent 为每项操作在任何启停动作前写入本地意图。失联和超时保留占用，原期限结束后可核实当前状态。核实在单元锁内只读完成，确认结果与原执行记录均可追查。

- `GET /api/projects/{id}/windows-runs/{runId}/runtime` 读取当前实例状态。
- `GET /api/projects/{id}/windows-runs/{runId}/logs` 返回当前进程的受限日志，最多 4096 字节。包装器读取当前一次启动的 stdout 和 stderr 完整行，报告截断并掩盖配置参数与环境变量。原生服务读取 Windows Application 日志，按本地固定的服务名事件源、当前 PID 和进程启动时间筛选事件。返回时再次核对权限、服务与 PID。日志正文只出现在授权响应中。
- `GET/POST /api/projects/{id}/windows-runs/{runId}/operations` 读取操作历史或提交带幂等键的操作。
- `POST /api/projects/{id}/windows-operations/{operationId}/reconcile` 核实原期限已结束的操作。

## 验证范围

### Windows 服务历史制品回退

在已成功且有较新服务修订的历史运行上选择“准备制品回退”。预览显示来源和当前修订、制品版本、SHA-256。需要当前资产访问和同环境的配置、发布、运维权限。服务身份、托管模式、目录、架构、绑定或目标作用域变化，以及运行结果未知、资产有其他任务占用时，系统会拒绝准备。

确认会将单元制品选回历史摘要，按固定发布版本组合和**当前**运行配置、环境变量、密钥版本与目标集合创建新计划。系统在同一事务内记录来源运行、预览时的服务实例修订、幂等键、单元版本及审计。同一个请求可安全重试。新计划需要按当前策略重新审批，发布限原资产和已复核的服务修订。执行前若实例修订或作用域变化，需要重新准备。

接口为 `GET/POST /api/projects/{id}/windows-runs/{runId}/rollback-plan`。提交包含 `idempotencyKey`、`unitVersion`、`currentRevision`。

`TestProjectWindowsRunsJournal` 通过 PostgreSQL、HTTP 路由和固定 Agent 回执验证了两个健康修订、拒绝回退当前修订、过期预览拒绝、创建和重试、当前参数与历史制品的组合、新计划无既有审批，以及实例再次变化后的派发阻断。恢复到预览时的修订后可派发该计划。Linux 服务历史回退的原有集成回归同时通过。

### 目标机版本保留

支持 `project-windows.retention.v1` 的 Agent 按计划的 `retainVersions` 清理旧版本。最新健康服务和上一个可恢复的健康版本始终保留。清理只在当前成功运行持有单元执行锁期间进行。每个旧版本先校验候选、发布清单及服务定义，再将清理意图写入本地日志。删除按已验证父目录句柄逐级打开，检查单链接、重解析点和对应的私有或单元 ACL。文件被占用或运行中止时，清理状态为待处理，下次健康发布会继续。界面可展开运行行，核对步骤、执行修订、当前制品摘要和清理结果。

### 实机驱动

从 `backend` 目录使用 Windows amd64 目标编译 `./fixtures/project-release/windows-scm-check`、`./fixtures/project-release/windows-scm-sample` 和 `./cmd/nt-app-runner`，在受控资产中分别命名为 `scm-check.exe`、`sample.exe` 和 `nt-app-runner.exe`，放在同一个受保护目录。以目标机获授权的 LocalSystem 测试身份执行下列命令，各模式在新建的项目、单元、端口和目录中验证首次发布、升级及健康失败后恢复。

```powershell
.\scm-check.exe -mode native
.\scm-check.exe -mode wrapper-go
.\scm-check.exe -mode node
.\scm-check.exe -mode python
```

Node 和 Python 模式分别读取同目录的 `node-runtime.zip` 和 `python-runtime.zip`，要求运行时在 ZIP 根目录，大小符合项目制品限制。驱动输出 JSON、使用仅绑定 IPv4 环回的临时端口，并在核实服务归属后停止和删除该次服务。独立证据目录位置在输出中给出。

`TestProjectWindowsRunsJournal` 使用隔离 PostgreSQL schema、真实路由和合约回执，覆盖幂等、互斥、审批入口、固定版本变量、脱敏、准备、切换回执、修订递增、通知、取消和原租约截止后的恢复证明。原生 SCM 合约另外覆盖受管入口、版本路径、服务账号、架构及伪造定义的拒绝。Agent 通道与本地 NTFS/SCM 的已有验证见 [Agent 执行记录](PDR-06-windows-agent-execution.md)。

2026-11-24 已在授权 Windows 11 专业版 x64 资产 `work` 上以 LocalSystem 运行 SCM 驱动。应用服务使用 LocalService 和各自的服务 SID。每次使用独立的服务名称和 NTFS 发布目录。原生 SCM、Go 包装器、Node.js 和 Python 四次均返回 `Passed: true`。

| 场景 | 四种服务的实际结果 |
| --- | --- |
| 首发与升级 | SCM 启动成功，环回 HTTP 响应正文摘要符合预期。 |
| 独立运维 | 停止后读取 stopped，启动及重启后读取 running，随后通过健康检查。 |
| 健康失败 | 故意改变期望正文摘要，执行日志返回 `health_failed_restored`，上一健康版本重新提供服务。 |
| 制品保留 | 第四次发布成功。驱动通过 NTFS 状态确认首次版本的公开目录和私有阶段目录均已删除。 |
| 清理 | 重新核实服务归属并停止，删除本次验收创建的服务。 |

随后在同一资产执行含运行日志的 V7 驱动。四种模式均返回 `Passed: true`。三个包装器从当前服务进程读取 stdout/stderr，确认出现样例输出并掩盖实际命令参数。原生 SCM 验证了按本次进程筛选的 Application 事件查询。驱动 SHA-256 为 `B65531C2E75B429DDD8B6806A58FC2711E4D1D5C69D2BBF1C32CB09C6E861EA1`。

V8 同资产两次故障演练也均返回 `Passed: true`。使用 `-mode native -fault file-in-use` 时，LocalService 请求写入受保护版本文件，Windows 返回 `ERROR_ACCESS_DENIED`。持有旧文件句柄期间新版本仍通过健康检查，清理记录为待处理。解锁后下一次健康发布完成旧公开目录和私有候选清理。使用 `-mode native -fault stop-timeout` 时，服务实际停留在 StopPending 13 秒，超过 10 秒策略。Agent 保留未知操作，拒绝重复执行。租约到期后，在没有重发启停动作的情况下核实服务已停止。两次均成功删除本次服务。V8 驱动 SHA-256 为 `E4134DC82C2FE37F4CD65C1624BA1DD6EABB77407F9A1FB9E0CEE38DB57D6663`。

前一轮 V6 驱动 SHA-256 为 `1579FDCA6109A72779EE51A0771DB1ABA44FFFD54F7AA8A7D9E91F822EDC08D3`，服务包装器 SHA-256 为 `E55595BECEF9B759779E259DF23A6244C90AA2E9060B37903E95A1EDE1EE00A1`。

### 控制面、TLS Agent 与 SCM 联调

`TestProjectWindowsServiceLiveAPI` 在隔离 PostgreSQL Schema 中创建一次性项目，用登录用户上传制品、创建计划并调用计划页使用的 HTTP 接口。测试在目标机启动已注册的 TLS Agent，为每次验证分配独立的单元、环回端口、SCM 服务和带中文及空格的 NTFS 路径。

在 `backend` 目录以 Windows amd64 编译 `go test -c -o windows-service-api.test.exe ./internal/application`，将得到的程序和前述 `sample.exe` 放入试点机同一受保护目录。为 LocalSystem 测试进程配置一次性实验数据库的 `NT_TEST_DATABASE_URL`，再指定试点机名称并运行用例。

```powershell
$env:NT_PDR_SCM_PILOT = $env:COMPUTERNAME
.\windows-service-api.test.exe -test.run '^TestProjectWindowsServiceLiveAPI$' -test.v -test.timeout 10m
```

2026-11-24，V5 在 `work` 的 Windows 11 专业版 x64 上运行通过，耗时 61.16 秒。测试使用登录用户、隔离 PostgreSQL、TLS Agent、LocalSystem 编排和 LocalService 原生服务，完成了以下步骤。

| 修订 | API 和目标机核实结果 |
| --- | --- |
| 1 | 首次发布成功，重复请求返回同一运行 ID。依次停止、启动、重启服务，重复操作返回原操作 ID，操作历史均为成功。三次独立查询分别读到 stopped、running、running，当前实例日志接口返回 200。 |
| 2 | 升级为第二份 ZIP，当前制品摘要与上传摘要一致。 |
| 3 | 将健康检查期望状态改为 201。服务返回 200，发布失败，当前服务恢复为修订 2 的健康制品。 |
| 4 | 核实历史修订 1 的摘要，在修订 3 上创建回退计划。发布成功，当前制品摘要恢复为修订 1 的摘要。 |

试点单元为 `ed53f614-8595-415d-91c4-4f1f1836a385`，首次运行 `d7b4a02c-6ae3-4861-927b-4f377f7eb048`，历史版本回退运行 `34c7d0b8-3ca0-4c5a-890b-c19c08b88b32`。V5 测试程序 SHA-256 为 `C7DB9488B7E1415C998A05839C670C77E133AD75668666B95F8C360D4B8BE9AD`。
