# 跨平台项目与发布中心一期验收

**验收结论：2026-11-24，用户确认一期通过。**

日期为 2026-11-24，候选数据库版本为 147。Linux 试点为 Debian 12 amd64 虚拟机，另以 Debian 13.7 amd64 systemd 容器补验语言模板。Windows 试点按约定为资产 `work` 上的 Windows 11 专业版 x64。账户从「项目与发布中心」进入，依次选择项目、部署单元、制品版本和计划。平台管理员按角色授予权限，项目成员还需具备对应的环境动作和资产权限。[一期操作手册](../implementation/project-release-phase1-operations.md) · [开发计划与工作包](../../CROSS-PLATFORM-PROJECT-RELEASE-CENTER-IMPLEMENTATION-PLAN.md)

## 发布门槛与实测结果

| 验收项 | 本轮证据 |
| --- | --- |
| 制品、构建与发布 | 手工上传、GitHub Actions 和 Jenkins 均通过固定制品进入正常发布流程。GitHub 成功运行 `45339232359` 的制品经 Linux TLS Agent 发布后逐一核对 68 个文件，取消运行 `45339285693` 已由上游和发布中心确认。Jenkins 构建 5 成功，独立可取消任务的构建 2 已取消。[GitHub](PDR-08-github-builds.md) · [Jenkins](PDR-08-jenkins-builds.md) |
| Linux 服务和容器 | 独立 Debian 中的 systemd 和 Docker 执行首次发布、升级、失败恢复和受管启停。实际重启 Linux 后，用新的 boot ID 核验服务和持久数据。Compose 在 2 GiB 来宾上连续通过三轮。[Linux 试点与容量](PDR-11-linux-release-verification.md) · [Compose](PDR-05-compose-agent-deployment.md) |
| Windows 服务 | `work` 实际安装、启停和卸载 Agent。原生 SCM 和 Go、Node.js、Python 包装器验证日志、健康回退、保留策略。另注入旧文件被占用、服务 SID 拒绝写入和 StopPending 超时。正常项目 API 经 TLS Agent 完成四个修订，含升级失败恢复和独立历史回退，耗时 61.16 秒。[Agent 安装](PDR-03-windows-agent-installation.md) · [服务](PDR-06-windows-service-runs.md) |
| IIS | 静态、ASP.NET Framework 4.x 及 ASP.NET Core 10.0.15 各完成五次发布。另实测 HTTPS/SNI、证书指纹、绑定冲突及已有站点接管。真实 API 经 TLS Agent 完成发布和四次启停操作，数据库时钟交替偏移正负两秒的复验耗时 85.24 秒。[IIS](PDR-07-iis-windows11-pilot.md) |
| 模板与主机准备 | 模板按系统、架构、模式、入口和运行时配置校验，AI 草稿须经预览和审查。Windows 专用运行时、已启用 IIS 角色的幂等检查、独立 Linux 安装和重启后复核均有记录。在 Debian 13.7 amd64 的隔离 systemd 容器中，Node.js 20.20.2 与 ASP.NET Core 10.0.15 均从普通模板预览、审查保存、目标机预检进入首次发布，独立 HTTP 请求读到对应版本，分别耗时 20.96 秒和 17.40 秒。各语言与宿主组合见操作手册。[语言模板](PDR-09-runtime-templates-ai-drafts.md) · [主机准备](PDR-09-shared-host-preparations.md) |
| 授权、恢复与日志 | 审批绑定计划摘要，执行前复核权限和资源占用。连接中断后保留未知状态，核实目标实例及日志后才释放占用。恢复操作与首次执行使用独立权限及幂等键。服务实例日志脱敏，通知和审计记录关联运行。[恢复](PDR-10-service-operation-recovery.md) · [日志](PDR-10-service-logs.md) · [通知](PDR-10-release-notifications.md) |
| 容量和并发 | 2 CPU、2 GiB 的文件发布演练持续 2 分 1.894 秒，成功 57 次，拒绝 58 次并发冲突，取消 1 个队列项，最终保留 3 份、清理 54 份、占用归零。这是本次短时基线。[记录与复验入口](PDR-11-linux-release-verification.md) |
| 迁移与数据恢复 | 使用独立 PostgreSQL 执行 schema 逐版升级，检查项目与制品引用、全量及控制面备份恢复、恢复后活动运行的隔离。目录模型共登记 163 张表。[迁移测试](../../../tests/project_release_migration_test.py) · [数据模型](../data-model.md) |

项目模块可通过控制面环境变量 `NT_PROJECT_RELEASE_DISABLED=true` 停用，重启控制面使设置生效后，项目 API、AI 项目上下文及后台构建核验均受该设置约束。模块开启时仍按项目、环境、资产和执行模式授权。ZIP 制品上限为 32 MiB，展开上限为 128 MiB；每项目最多登记 32 个来源。[配置与权限](../implementation/project-release-v1.md) · [试点开关回归](../../../backend/internal/application/project_pilot_test.go)

## 试点收尾与适用范围

- `work` 上按部署单元所有权核实并删除测试服务、13 个临时站点及对应应用池、4 个试点 HTTP.sys 注册、测试证书及私钥、21 个计划任务和测试目录。复查上述项目余数均为零。保留本次启用的 IIS 角色和 Microsoft ASP.NET Core Hosting Bundle 10.0.15 供确认；本次启用 IIS 时创建的默认站点已停止并关闭自动启动。
- GitHub 测试仓库保留经授权提交的工作流、构建脚本、标签及不可变测试预发布。创建预发布后，仓库级 Release 不可变设置已恢复到原来的关闭状态。[固定工作流与上游记录](PDR-08-github-builds.md)
- Windows 运行证据限于 `work` 的 Windows 11 x64。Windows Agent 的自动启动配置已核实，操作系统重启后的 Windows 服务启动另待实测。公共 MSI 首次安装在该机触发既有 Node 或待重启保护条件；本轮没有修改这些运行时。已实测的语言和部署方式逐项列在[平台矩阵](../implementation/project-release-phase1-operations.md)。
- GitHub 与 Jenkins 的归档直接发布至 Linux amd64 文件单元。Windows SCM 和 IIS 测试使用各自目标匹配的试点制品。浏览器自动化中的模拟 API、AI 测试用模型及真实目标机执行在对应记录中分别标明。

## 本地验证

最终隔离 PostgreSQL 项目回归通过 79 项，10 项需专用环境的用例由试点及专项执行。Windows 模板派发和历史版本兼容另在真实 PostgreSQL 上通过，分别耗时 10.50 和 9.49 秒。项目整轮结果保存在本地 `.local/pdr/phase1-lab/regression-checks/verification.json`。

Linux amd64 的后端全包 `go test ./...` 和 `go vet ./...` 均成功，66 个含测试的软件包报告通过。需外部系统、原生服务或数据库的场景由前述专项独立运行。前端生产构建与类型检查通过。独立 Edge 浏览器验证 IIS/Compose 的 10 个运行面板场景，以及 3 个语言模板场景，覆盖 Linux 的非同名运行组和 Windows Node.js/Python 默认包装器。浏览器验收使用模拟 API，执行结果由真实 PostgreSQL、TLS Agent 和对应目标平台验证。

针对 Windows，另由普通项目 API 将 Go、Node.js、Python 包装器及显式原生服务四种模板保存为固定方案与发布计划，再由派发代码对照本机登记校验账号、目录、程序、参数、超时和摘要。[模板到派发的集成回归](../../../backend/internal/application/project_windows_templates_dispatch_test.go)。原生 SCM 执行的四个修订与真实日志见 [work 服务试点](PDR-06-windows-service-runs.md)。

## 离线候选包

文件 `puppeteer-pdr-phase1-20261124.tar.gz` 共 1,058,845,621 字节，SHA-256 为 `5be5e785e8cfa687bd86bae299ebb3ac73fdfc20a7fc780b056bad76134e93b6`。构建输入指纹为 `090281d059316a9ce038e7efd90d48a52400534f77e8f05970fdab7a5552da49`。本地候选目录为 `.local/pdr/phase1-lab/upgrade-candidate/`，同目录提供 `SHA256SUMS` 和 `verification.json`。

四个组件镜像通过离线导入及发布清单验证，归档 30 项均逐项回读校验。控制面实测将已有 schema 110 的隔离实例升级为 147，保留原实例 ID、业务设置及其修订。HTTPS 首页内容与构建清单一致，API 经 Web 代理到达控制面。包内包含 Linux 与 Windows amd64 Agent、Windows 服务包装器及试点操作说明。该版本作为本地候选提交确认。

## 本地 Docker 升级记录

2026-11-24，已将受管项目 `puppeteer-r17-core` 从 schema 110 升级为 147。Web、控制面、图形服务和渲染器均使用 `pdr-phase1-20261124` 镜像，本机独立部署执行器也已切换到候选包中的匹配二进制。原 PostgreSQL 容器、数据卷、实例标识、用户、资产、业务设置及端口映射均核对一致。

升级前的数据库、角色、配置和应用文件保存在部署卷 `puppeteer-r17-core_deployment` 的 `backups/upgrade-pdr-phase1-20261124T093819Z/`。已在隔离 PostgreSQL 中恢复数据库并核对业务数据。升级后经 HTTPS 检查 `/healthz`、首页和 `/projects`，页面内容与验收包中的前端清单一致。本地脱敏记录为 `.local/pdr/phase1-lab/local-rollout/verification.json`。

## 复核与回退

部署前备份数据库、制品对象与机器密钥，保留原版组件和执行器。先在隔离实例导入候选组件、迁移数据库、核对 schema 及能力，再用授权测试项目执行发布。对业务版本使用项目的回退计划，审批匹配后执行。对控制面升级，先停止新的项目动作、核实在途运行，再恢复匹配的应用版本和经过验证的备份。备份恢复后的未知操作需重新核实。[恢复演练](../../../tests/project_release_migration_test.py) · [项目运维](../implementation/project-release-phase1-operations.md)
