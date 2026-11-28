# beta0.13 源码候选

## 跨平台发布中心三期

升级这版源码候选会迁移数据库至 165，系统能力修订号为 135。已分别验证日常数据副本从 158 升级、含桌面采样回执的隔离数据库从 159 升级，以及使用升级前备份恢复旧版。发布计划按部署方式显示可用操作。[候选镜像与升级记录](../../docs/backend/acceptance/PDR-phase-three-rollout.md)

- Windows 桌面计划可以分组发放安装包、登记安装结果，并在已授权用户的会话中启动程序或启用登录启动。[桌面会话](../../docs/backend/implementation/windows-desktop-session.md) · [终端分批](../../docs/backend/implementation/desktop-distribution-batches.md) · [绿色软件](../../docs/backend/implementation/windows-desktop-packages.md)
- 管理员绑定蓝、绿两个应用入口后，操作员可在计划中调整真实请求的比例。页面显示两端健康、请求量、错误率和响应耗时，越过设定阈值时流量返回蓝端。[配置蓝绿路由](../../docs/backend/implementation/release-traffic.md)
- Windows 容器部署单元可核对主机与镜像兼容性、部署固定摘要的镜像、检查健康并回滚。在 Windows 11 Pro 构建 26300 和 Server Core LTSC 2022 构建 20348.5873 上，进程隔离和 Hyper-V 隔离均已验证首次发布、升级和回滚的实际 HTTP 响应。[Windows 容器执行器](../../docs/backend/implementation/windows-containers.md)
- Kubernetes 计划可跨集群更新已授权命名空间内的 Deployment。每个目标单独记录进度和失败原因，可只重试失败目标或恢复原镜像。[多集群发布](../../docs/backend/implementation/kubernetes-releases.md)
- 失败或结果未明的运行可发起 AI 分析。授权限定到原运行和目标，超出授权的建议可转为新的变更计划并重新审批。[受控 AI 修复](../../docs/backend/implementation/release-ai-repair.md)

## Windows 远程桌面自动调整分辨率（2026-11-28）

拖动浏览器窗口或切换全屏后，桌面先按比例缩放。窗口大小稳定 0.5 秒后，工作区按当前画质和可用空间自动重连，远端 Windows 桌面随之改变分辨率。重新连接期间画面会短暂刷新。后台标签页回到前台时再应用新的尺寸。

已连接的桌面遇到临时网络或网关中断时会自动重试，最多五次。关闭标签页、管理员终止、远端注销或空闲超时会结束连接。如果访问策略需要重新输入动态口令，点击「重连」即可继续验证。此时拖动窗口会保留当前桌面。

## 日常远程桌面稳定性修复（2026-11-27）

日常 Web 与后端的镜像标签为 `pdr-rdp-stable-20261127`，维护分支 `codex/rdp-session-stability` 的源码提交为 `69dd0d6c`，数据库版本为 158。

Windows 远程桌面在登录时按窗口大小和画质协商分辨率。拖动浏览器窗口时，页面按比例缩放桌面，并将鼠标位置换算到远端像素。需要更大的远端工作区时，可调整窗口后点「重连」。修复前图形网关会在登录后调整显示尺寸时退出。此次修复采用 Guacamole 的固定会话分辨率模式。[Guacamole 显示设置](https://guacamole.apache.org/doc/1.6.0/gug/configuring-guacamole.html#display-settings)

## Windows 桌面会话采样（开发分支，2026-11-27）

支持按固定计划和目标资产登记一次桌面采样。操作员核对目标用户的公钥指纹，目标用户在自己的 Windows 桌面确认指定程序的运行状态。升级此候选版本需要数据库迁移 159，功能清单修订号为 134。[桌面会话采样指南](../../docs/backend/implementation/windows-desktop-session.md)

## 日常后端回执兼容更新（2026-11-27）

后端镜像标签为 `pdr-receipt-time-20261127`，Web 继续使用 11 月 26 日的构建。文件发布历史按 PostgreSQL 的微秒精度比对时间列，并以原始精度校验请求摘要和执行回执。门户教学项目的测试计划现可查看原始执行时间线。数据库版本为 158。[日常界面验收](../../docs/backend/acceptance/PDR-workspace-ux-daily.md)

在干净检出中运行 `python scripts/project-release/rebuild-workspace-baseline.py --release 2026-11-27` 可复建并核对后端。该步骤使用 11 月 26 日的本地基础镜像、脚本指定的 Go 编译镜像与 Go 依赖缓存。

## 项目工作区更新（2026-11-26）

日常 Docker 镜像标签为 `pdr-workspace-ux-20261126`，数据库版本为 158。项目导航可以直接搜索功能。项目概览展示各环境最近一次已核验的发布和当前用户可以处理的审批。发布记录可以追溯到对应计划和目标回执。

在「项目设置 → 项目密钥」可以生成或轮换内部密钥，环境可以分别固定密钥版本。四个教学项目分别演示多组件组版、Windows IIS 配置、生产晋级审批和静态站点发布复盘。[样例重建与空库验证](../../scripts/project-release/examples/README.md)

维护者可以在干净检出中使用上一版日常基础镜像重新构建，对照服务端二进制和完整前端清单的 SHA-256。所需镜像和编译环境见[日常版构建校验脚本](../../scripts/project-release/rebuild-workspace-baseline.py)。

## 一期工作区

本工作区的一期候选使用 schema 147、能力版本 126，交付范围为 Debian 12 amd64 和 Windows 11 专业版 x64 受控试点。项目发布中心采用按运行方式登记的专用能力。运维可设置 `NT_PROJECT_RELEASE_DISABLED=true` 停用项目发布入口。候选包使用独立本地标签，公共镜像发布需另行执行。

制品、手动构建、审批、分平台发布、启停、故障恢复、容量及升级验收见[一期验收记录](../../docs/backend/acceptance/PDR-11-phase-one-acceptance.md)。应用配置、目标预检、日志、回退与试点限制见[操作手册](../../docs/backend/implementation/project-release-phase1-operations.md)。

## 二期开发工作区

二期候选使用 schema 157、能力版本 133。项目所有者可为固定来源和生产单元[预约生成晋级草案](../../docs/backend/acceptance/PDR-12-plan-schedules.md)，或[授权 OAuth 服务客户端创建草案](../../docs/backend/acceptance/PDR-12-plan-service-grants.md)。[手动晋级](../../docs/backend/acceptance/PDR-12-plan-promotion.md)和 [CI Webhook](../../docs/backend/acceptance/PDR-12-plan-webhooks.md)同样使用固定制品。Linux 和 Windows 任务支持[固定成功条件](../../docs/backend/acceptance/PDR-13-task-result-contract.md)和[调度时间预览](../../docs/backend/acceptance/PDR-13-task-schedules.md)。登记的 Linux 和 Windows 任务可领取运行、归档结果，并通过系统或平台调度。固定计划支持 Windows 安装器、分批滚动、IIS 回环代理、中断续查和漂移核验。具体试点状态见[二期验收记录](../../docs/backend/acceptance/PDR-phase-two.md)。

## 早期切片变更记录

- 新增“我的项目”：创建、编辑、搜索、分页、归档及恢复。
- 新增 `project.manage` 模块权限，与项目所有者/维护者/查看者角色取交集；管理员不自动获取其他人的项目。
- 新增 schema 111 的个人项目、schema 112 的组件/环境/部署单元、schema 113 的目标资产关联、schema 114 的成员关系、schema 115 的环境变量及项目密钥、schema 116 的运行配置、schema 117 的 ZIP 制品和内容分块、schema 118 的部署单元固定制品引用、schema 119 的平台文件头报告、schema 120 的不可变版本组合及固定条目、schema 121 的单元计划快照及资产/密钥引用、schema 122 的预检报告；能力版本 102。
- 归档与修改使用版本检查，变更和操作审计在同一事务中提交。
- 新增项目配置页，支持组件、环境和部署单元定义的增删改查、兼容校验及同项目引用保护。
- 新增目标资产面板：分页搜索授权资产、关联/解除关联、实时权限复查与基础检查报告；撤权、停用或删除后隐藏资产信息。
- 新增成员管理：按完整用户名添加、调整角色、移除；归档后保留撤权入口；成员不继承所有者资产权限。
- 新增环境变量、项目密钥及固定版本引用；密钥加密保存且不回显，轮换不改变已有引用；所有版本纳入备份密钥验证。验收见[变量与密钥](../../docs/backend/acceptance/PDR-01-variables.md)。
- 新增部署单元运行配置：程序/有序参数/工作目录/超时和目标机本地健康检查定义；Linux/Windows 路径校验；已有配置时阻止直接更换运行方式。验收见[运行配置](../../docs/backend/acceptance/PDR-01-runtime.md)。
- 新增 ZIP 制品上传、版本管理、下载和删除；校验 SHA-256、路径、CRC 及展开上限，支持项目/实例配额，制品内容纳入备份恢复。验收见[制品管理](../../docs/backend/acceptance/PDR-02-artifacts.md)。
- 新增部署单元制品选择/更换/解除、声明平台匹配、内容复验、并发版本检查及引用中删除保护。引用随完整或控制面备份恢复，缺失内容不自动解除引用。见[固定引用验收](../../docs/backend/acceptance/PDR-02-unit-artifact.md)。
- 新增 PE/ELF 头识别、明确冲突阻断、托管/未知内容提示和旧制品重新检查；选择时重新验证原始内容，报告纳入备份。见[平台证据验收](../../docs/backend/acceptance/PDR-02-platform-inspection.md)。
- 新增不可变版本组合，支持多组件、多平台固定制品与清单摘要、内容复验、引用保护和备份恢复。见[版本组合验收](../../docs/backend/acceptance/PDR-02-versions.md)。
- 新增单元发布计划定义，固定配置/变量/密钥版本/目标清单，显示配置变化并按当前权限隐藏资产信息，保护组合与依赖不被删除。见[计划快照验收](../../docs/backend/acceptance/PDR-04-plan-snapshots.md)。
- 新增控制面预检：固定内容、配置、密钥与检查人授权复核，保存最近 10 份有时效的报告，历史目标信息按当前读者权限隐藏。执行器与远端预检仍为阻断/未知，不能部署。见[预检验收](../../docs/backend/acceptance/PDR-04-control-plane-preflight.md)。
- 部署能力明确为未实现；专用运行配置、完整预检、完整 ABI/运行时校验、历史运行保留和远端部署将在后续切片推进。
- 新增内部执行协议基础：只读探测报文、完整请求授权绑定、能力校验及结果未知状态处理；通过 Linux 与 Windows 原生协议测试，尚未接入网络执行器。无数据库/API 能力变更。见[协议基础验收](../../docs/backend/acceptance/PDR-03-protocol-foundation.md)。
- 新增 schema 123 的内部单资产探测运行、步骤和状态事件：幂等请求、跨项目资产占用、分发前提交、可信回执校验、事务审计及恢复隔离。能力版本仍为 102，尚无用户触发入口或实际远端探测。见[运行持久化验收](../../docs/backend/acceptance/PDR-03-probe-persistence.md)。
- 后续 schema 124 接入受认证的内部只读探测通道，要求管理端显式绑定 Agent 本机资产并在 Agent 本地启用；固定采集平台、服务管理器及 Windows IIS 管理模块目录存在性。新增连接代次复查、重复请求拒绝、通道故障转未知及恢复解除绑定。Linux TLS 链路和 Windows 本机采集通过验证；能力版本仍为 102，没有用户触发入口或部署写操作，Windows Agent 安装限制保持。见[通道验收](../../docs/backend/acceptance/PDR-03-agent-probe-channel.md)。
- 能力版本 103 新增 Agent 本机资产绑定管理 API 与页面：当前密码/MFA 复核、绑定和资产双版本检查、状态查询及权限过滤、已撤销设备解除绑定、提交后旧连接失效。schema 保持 124；尚未开放探测运行和发布执行入口。见[绑定管理验收](../../docs/backend/acceptance/PDR-03-probe-binding-management.md)。
- schema 125 接入受维护框架管理的探测过期扫描，增加活动步骤的键集索引；分页、跳过锁定记录、逐条事务审计、故障后继续扫描及维护暂停/恢复已接入。排队超时取消，分发超时转未知并保留资产占用，不自动重发探测。能力版本仍为 103。见[过期维护验收](../../docs/backend/acceptance/PDR-03-probe-expiry-maintenance.md)。

- 能力版本 104 开放只读探测运行管理：计划内选择目标、创建幂等记录、显式开始、取消/停止等待、分页历史及当前权限脱敏详情。Linux TLS Agent 与 HTTP 接口连通；失败不自动重发，未知结果保留占用。schema 保持 125，部署写操作仍未开放。见[运行管理验收](../../docs/backend/acceptance/PDR-03-probe-runs-management.md)。

- schema 126 / 能力版本 105 新增未知结果人工核对和只读探测占用解除：保持原始 unknown 状态，记录核对人、时间及说明；截止时间、当前权限、密码/MFA、事务审计和幂等控制共同保护解除流程。新能力 projects.probe-reconciliation，部署写操作仍未开放。见[人工核对验收](../../docs/backend/acceptance/PDR-03-probe-reconciliation.md)。

- 能力版本 106 新增探测事件历史：详情在同一事务返回当前状态和事件链，展示创建、开始、结果、取消、超时、恢复隔离及人工解除；不输出全局事件编号、敏感请求或远端程序输出。schema 保持 126，部署写操作仍未开放。见[事件历史验收](../../docs/backend/acceptance/PDR-03-probe-events.md)。

本候选不更改现有已发布镜像默认值。升级包含增量迁移；回退不得直接删除项目表或恢复旧数据库覆盖新数据。

验证与开发状态见 [PDR 首批验收记录](../../docs/backend/acceptance/PDR-00-01.md)、[配置定义验收](../../docs/backend/acceptance/PDR-01-configuration.md)、[目标资产验收](../../docs/backend/acceptance/PDR-01-targets.md)及[成员验收](../../docs/backend/acceptance/PDR-01-members.md)。

- Windows Agent 私有凭据存储基础：受保护 ACL、句柄检查、重解析点/硬链接拒绝、独占创建和刷新后替换，接入配置读写与密钥轮换；修复待切换密钥写入失败却修改内存，以及轮换绕过已配置传输设置的问题。schema 126 / 能力版本 106 保持，Windows CLI 启动限制继续保留，服务安装和生命周期尚未交付。见[私有存储验收](../../docs/backend/acceptance/PDR-03-windows-private-storage.md)。

- Windows Agent 内部服务状态处理器：接入共享运行循环、私有配置校验、启动/停止/关机与超时等待；初始化和清理完成前不报告终止，异常返回固定错误码。Windows 原生处理器测试通过，SCM 安装和真实系统服务验收尚未完成，公开启动门禁保持；schema 126 / 能力版本 106 不变。见[处理器验收](../../docs/backend/acceptance/PDR-03-windows-service-handler.md)。

- Windows Agent 机器凭据配置：新增仅 SYSTEM/Administrators 的 ACL 配置和逐次进程身份检查；服务工厂要求 LocalSystem，防止以个人配置替代机器配置。权限规则、普通账号拒绝和既有存储回归已原生验证；提升管理员及 SYSTEM 真实读写测试因本机令牌不足跳过，未计入通过。SCM 安装与 Windows 启动门禁保持；schema 126 / 能力版本 106 不变。见[机器身份验收](../../docs/backend/acceptance/PDR-03-windows-machine-identity.md)。
