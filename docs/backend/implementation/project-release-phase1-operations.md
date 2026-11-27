# 项目与发布中心一期操作手册

适用版本为 2026-11-24 一期候选版。操作入口在「项目与发布中心」。选择项目，在「配置」中打开部署单元，进入运行配置和发布计划。管理员为账户授予项目管理功能后，项目成员仍需取得相应环境的配置、部署或运维权限，以及目标资产的访问权。可执行的模式以当前试点开关、后端能力和目标 Agent 公告为准。

## 选择部署方式

一期试点包括 Debian 12 amd64 虚拟机和 Windows 11 专业版 x64 资产 `work`。Linux 语言模板另在 Debian 13.7 amd64 隔离容器中，以真实 systemd 管理器运行。下表区分可填写的模板与实际跑过的样例，便于在发布前核对运行时、打包方式和本次验证范围。

| 组件 | Linux | Windows |
| --- | --- | --- |
| Node.js | systemd 模板使用已登记服务账号可执行的 Node 解释器和包内 JS 入口。Node.js 20.20.2 已通过模板、首发及 HTTP 核验。Compose 另用固定摘要镜像实测启停与升级失败恢复。 | 选「包装器托管」，ZIP 含匹配架构的 `node.exe`、应用入口和固定依赖。解释器填包内 EXE 在声明发布根下的绝对路径，JS 参数用包内相对路径。试点已实测。 |
| Python | systemd 模板使用目标兼容的 Python 解释器或独立虚拟环境和包内入口。Debian 试点通过 TLS Agent 发布 Python HTTP 服务，完成启停、日志和回退。 | 选「包装器托管」，ZIP 含可重定位的 Windows Python、应用入口和依赖。解释器指向包内 `python.exe`，脚本用相对路径。试点已实测。 |
| Go | 将目标架构的可执行文件和资源放入 ZIP，保留可执行位。systemd 直接运行包内入口。使用 CGO 时核对目标库和 ABI。Debian 已实测 Go 服务升级、健康失败恢复。 | 普通控制台 EXE 选「包装器托管」。实现 SCM 服务协议的 EXE 可用原生服务模式。两种方式均在 `work` 实测。 |
| .NET | systemd 模板中填管理员所有的 `dotnet` 解释器与包内 DLL。框架依赖应用需随包提供 `.deps.json` 和 `.runtimeconfig.json`，确认宿主有匹配的共享运行时，HTTP 监听地址与计划健康端口一致。ASP.NET Core 10.0.15 已通过模板、首发及 HTTP 核验。 | Web 应用选 IIS ASP.NET。Framework 4.x 使用 CLR v4.0 / Integrated；ASP.NET Core 使用无托管 CLR 的独立应用池和匹配的 Hosting Bundle。静态站点使用 IIS 静态模式。三个 IIS 场景均已实测。 |

Linux systemd 模板填写独立运行账号和运行组，组名留空时取与账号相同的名字。核对该组与 Agent 单元登记一致。旧配置若缺组，可重新预览并审查含正确组名的模板，生成新计划。Linux 语言模板根据声明的发布目录生成逻辑 `current` 工作目录，Agent 启动时将其替换为受管版本路径。Windows 包装器的工作目录、程序或随包解释器都要落在声明的发布根内。原生 SCM 单元则固定包内服务 EXE 和目标系统目录作为工作目录，使用 LocalService 或 NetworkService、独立服务 SID、手动启动、30 秒启动和 10 秒停止。显示名填 `Next Terminal <单元服务短名>`。需要传入项目变量或版本化密钥的 Windows 应用使用包装器。[Linux 试点](../acceptance/PDR-11-linux-release-verification.md) · [Windows 服务试点](../acceptance/PDR-06-windows-service-runs.md) · [IIS 试点](../acceptance/PDR-07-iis-windows11-pilot.md)

## 配置单元和准备环境

1. 在项目中新建组件、环境和部署单元。选择技术栈、目标 OS、架构及部署方式，关联现有资产。在环境策略中分配配置、部署、审批和运维权限。
2. 目标管理员将已注册的 TLS Agent 绑定到该资产，按项目和单元登记执行范围。Linux systemd 使用 `serviceUnits` 配置账号、组和发布父目录；Linux 文件或 Compose 使用 `fileUnits`。Windows 服务使用 `windowsServiceUnits` 配置私有根、发布根和服务身份，按模式预置原生入口或包装器。IIS 在 Windows `fileUnits[].iis` 中登记站点、应用池和绑定。Agent 本地完成初始化并重新连接后，可在计划中检查目标能力。[Linux 服务准备](../acceptance/PDR-05-systemd-agent-deployment.md) · [Compose 准备](../acceptance/PDR-05-compose-agent-deployment.md) · [Windows Agent 安装](../../../backend/deploy/WINDOWS-AGENT.md) · [IIS 本地登记](../acceptance/PDR-07-iis-windows11-pilot.md)
3. 在「运行配置」打开「从语言模板填写」，核对发布目录、制品相对入口、解释器、运行账号、健康端口和路径。可将预览保存为方案版本，在「已审查的方案版本」选择「应用到运行配置」。核对并保存实际配置、版本保留数及健康检查。Node 的原生扩展、Python 的二进制依赖和 Go 的编译目标都需与资产匹配。[模板和专用运行时包](../acceptance/PDR-09-runtime-templates-ai-drafts.md)
4. 缺少项目专用运行时时，建立独立准备单元、固定运行时 ZIP 和入口，按模板审查和审批。Windows 专用准备还要固定消费服务和读取 SID。需要安装系统共享组件时，打开计划详情的「主机共享环境准备」，选择管理员预登记的来源，由另一人审批后执行。结果为「等待重启」时，由资产管理员安排重启，再执行检查，确认状态为就绪。[共享环境准备](../acceptance/PDR-09-shared-host-preparations.md)

## 从制品发布到单台资产

1. 上传与平台匹配的 ZIP，或从已配置的 GitHub/Jenkins 来源取得固定制品。核对 SHA-256，将制品绑定到单元，创建发布版本和固定计划。Compose 需先保存受管配置，将下载的 `compose-release.json` 放到 ZIP 根目录，并在目标机准备对应摘要的镜像。IIS 需核对绑定、端口、主机名和 HTTPS 证书归属。[制品和版本](../acceptance/PDR-02-artifacts.md) · [GitHub 构建](../acceptance/PDR-08-github-builds.md) · [Jenkins 构建](../acceptance/PDR-08-jenkins-builds.md)
2. 在计划详情选择固定目标，点「运行控制面预检」，查看制品、配置、变量和授权检查。Linux SSH 预检可额外读取目标架构、目录和磁盘信息，需要已确认的主机公钥。Windows 服务在「Windows 服务计划检查」选目标并点「检查计划兼容性」。systemd 可在已排队运行中点「检查目标」。检查失败时先处理对应项；改了单元配置就重新生成计划。[控制面预检](../acceptance/PDR-04-control-plane-preflight.md) · [SSH 预检](../acceptance/PDR-03-linux-ssh-preflight.md)
3. 环境要求审批时，在「发布审批」提交申请，由独立审批人核对目标、版本和计划摘要。发布人选择自己的有效审批。配置、授权或快照变化后，重新核对当前计划与审批。
4. systemd、文件、Compose 和 IIS 在各自发布面板选目标后点「创建并发布」，已创建且仍排队的运行可点「开始」。Windows 服务点「发布到所选资产」。打开同一运行详情，核对步骤、终态、修订、当前制品摘要和健康结果。升级时绑定新制品，生成新版本、计划并重复以上步骤。

## 启停、查看日志与故障恢复

| 目的 | 页面操作和结果核对 |
| --- | --- |
| 停止、启动或重启应用 | 从当前已核实运行打开对应服务、Compose 应用或 IIS 站点的管理入口。systemd 可在操作历史中开始已排队的操作。确认操作终态后重新读取服务实际状态、当前容器状态或当前站点状态。Windows 点「管理Windows 服务」执行，再点「查询服务状态」看实际 SCM 状态与 PID。 |
| 取消发布或核实超时 | 排队发布可取消。已派发的请求被取消、断线或超时时，先打开原运行及操作历史。发布行使用「核实已完成结果」或 Windows 的「核实结果」。Windows、IIS 和 Compose 独立启停在原期限结束后，使用操作历史里的「核实当前状态」。systemd 独立操作先核实已完成回执，符合条件时可选「结束中断操作」。证据不足或恢复后隔离时，保留占用并核实目标机上的受管实例、固定版本和本地执行日志。 |
| 处理健康失败 | 看运行详情中的恢复步骤及当前制品摘要。升级失败且已恢复时，本次运行为失败，上一健康版本继续服务。首次安装失败时，按模式查看候选服务停止或站点、容器恢复初始状态的结果。 |
| 主动回退历史版本 | 找到已核实的历史健康运行。Windows 服务点「准备制品回退」，其他模式点「准备版本回退」。复核来源制品和当前修订后生成新计划。systemd 和 Windows 服务沿用当前运行配置与历史制品；IIS 恢复历史站点配置及健康检查，Compose 恢复历史容器定义及健康检查。回到新计划，按当前策略重新审批、发布并核实实际状态。 |
| 查看实例日志 | systemd 在当前运行详情点「查看日志」，读取当前启动实例的 journald 输出。Windows 点「查询服务状态」，在运行中点「读取当前进程日志」。包装器显示受限 stdout/stderr；原生服务查询对应提供者和 PID 的 Application 事件。两种服务入口都按权限返回经过脱敏的近期输出，最多 4 KiB。IIS 与 Compose 的运行详情提供步骤和健康观测，应用原始日志由目标机管理员按站点或容器日志权限查看。 |

每次核实都应确认资产、运行 ID、最近检查时间、当前修订和健康状态。运维动作记录、发布历史以及当前实例状态分别保留，便于说明某次升级失败后哪个版本仍在运行。[服务运维](../acceptance/PDR-10-service-operations.md) · [中断操作核实](../acceptance/PDR-10-service-operation-recovery.md) · [实例日志](../acceptance/PDR-10-service-logs.md)

## 发布结果通知

管理员在通知中心配置可用渠道、接收人绑定和通知规则，选择发布成功、失败、结果未知或取消事件，并指定发起人或具备权限的人员。收件人在投递前仍需具备项目环境的运维权及目标资产访问权。用通知中的运行 ID 打开计划详情核实结果；检查漏收时先核对规则事件、渠道、收件人权限、免打扰及投递重试记录。健康失败后自动恢复仍按发布失败通知。[发布结果通知](../acceptance/PDR-10-release-notifications.md)

