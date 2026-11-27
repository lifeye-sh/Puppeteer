# 项目与发布中心一期实施记录

## 当前候选版本

2026-11-24 一期候选版使用 schema 147。发布中心按部署模式提供 Linux 文件、systemd 和 Compose 发布，以及 Windows 服务和 IIS 发布。具体入口由试点开关、当前用户权限及绑定 Agent 的执行能力决定。Linux 在 Debian 12 amd64 验证，Windows 在 `work` 的 Windows 11 专业版 x64 验证。

操作员可以按平台和语言选择模板，再按制品、计划、审批、发布及运维顺序操作。见[一期操作手册](project-release-phase1-operations.md)。各模式的实际运行环境、故障演练和回退结果见[Linux 试点](../acceptance/PDR-11-linux-release-verification.md)、[Windows 服务](../acceptance/PDR-06-windows-service-runs.md)及[IIS 试点](../acceptance/PDR-07-iis-windows11-pilot.md)。

## 历史版本快照

以下各节按开发批次保留当时的 API、schema、能力版本和待办说明。查询当前实现与开放范围时，以文首操作手册和本期试点记录为准。早期批次在 schema 138、能力版本 125 时完成固定计划和 Windows 兼容性检查，随后接入原生 SCM、IIS 及其控制面运行接口。

### 早期领域边界

Windows 准备恢复补充（2026-11-24）：独立恢复 v2 能力接入未接收请求的持久化取消，以及准备成功但回执丢失后的摘要查询；保持同一日志锁、过期租约、新授权和修订检查，不自动执行或重跑。48 个 Windows 原生顶层用例通过，无跳过；真实 SCM/IIS 和控制面协调器仍待接入，见[Windows 准备恢复 v2 验收](../acceptance/PDR-06-windows-preparation-recovery-v2.md)。

Windows 计划检查补充（2026-11-24）：能力版本 125，schema 138 不变。新增显式包装器托管配置、进程上限、独立 Windows 语言模板、计划到准备请求的严格映射，以及带环境/资产权限复查和事务审计的兼容性检查 API/页面。旧配置与旧模板保持原生服务语义，不改变历史计划摘要。检查通过不开放部署；持久化协调器和恢复操作仍待接入，见[Windows 计划检查验收](../acceptance/PDR-06-windows-plan-compatibility.md)。

Windows Agent 安装补充（2026-11-24）：新增机器私有目录首次注册、固定服务安装、状态查询、启停与停止后卸载，以及真实 SCM/LocalSystem 身份门禁下的运行入口；注册意图在请求前持久化，异常不重发。已接入设备管理页预览说明。原生文件与模拟 SCM 验证不代替真实特权生命周期，Windows 发布 API/UI 等剩余工作继续保留，见[Windows Agent 安装验收](../acceptance/PDR-03-windows-agent-installation.md)。

Windows 本地预置入口（2026-11-24）：新增独立 `--provision-windows-units` 命令，读取机器私有配置和本地固定摘要包装器，串联执行日志、发布绑定与包装器预置；重复预置仅接受已存在且内容/绑定完全一致的包装器。原生文件、身份门禁和批次校验专项通过；基础目录创建、真实 LocalSystem 完整流程、服务安装与生产 API/UI 仍待完成，见[Windows 本地预置验收](../acceptance/PDR-06-windows-local-provisioning.md)。

Windows Agent 服务执行接入（2026-11-19）：增加默认关闭的单元执行开关和独立执行能力清单；远端只引用已经准备好的请求/配置/清单摘要，Agent 在同一日志锁内读取固定定义并执行切换。准备摘要持久化到执行记录，已接通历史状态查询和中断只读核实，保持中断失败语义。生产 Windows 安装入口、HTTP/UI 协调器与真实特权 SCM/IIS 验收仍待完成，见[Windows Agent 执行验收](../acceptance/PDR-06-windows-agent-execution.md)。

Windows Agent 准备接入（2026-11-19）：增加本地 Windows 发布单元配置与目录/归属检查、启动前日志检查、专用准备能力握手，以及带当前授权复查的内部准备调度、准备状态查询和过期准备取消。制品与程序配置分体传输，回执只返回准备状态和摘要；已补充真实 yamux 流的取消、撤权、截断、篡改和查询重放测试。Windows 公开安装入口、服务执行/核实通道和生产 API 协调器仍待完成，见[Windows Agent 准备验收](../acceptance/PDR-06-windows-agent-preparation.md)。

Windows 中断恢复补充（2026-11-19）：已增加不暴露路径/参数的准备状态查询、未进入服务执行的过期准备取消，以及服务执行阶段的只读版本/身份/PID/健康核实。恢复记录保留为中断失败，不续跑旧请求；新请求必须通过修订与租约校验。Windows 原生强杀、持久化恢复及后续新请求测试通过，Agent/API 和真实特权 SCM 验收仍待完成。见[Windows 中断恢复验收](../acceptance/PDR-06-windows-interruption-recovery.md)。

Windows 准备链路补充（2026-11-19）：新增只读服务 SID 预留和本地固定 Scope；`projectwindowsjob.Prepare` 以独立私有日志串接 ZIP 校验、候选、只读副本及包装器配置，与切换共用锁，并阻断未知或未消费的准备结果。原生 SID、NTFS 日志及强杀恢复已验证，真实 LocalSystem 制品/服务全链路和 Agent/API 仍待完成。见[Windows 制品准备验收](../acceptance/PDR-06-windows-preparation.md)。

Windows 服务切换补充（2026-11-19）：内部 `projectwindowsjob` 已实现固定发布回执/包装器摘要/单元 SID 的版本切换、动作前持久化、健康失败恢复上一健康版本、未知结果阻断及 NTFS 进程死亡恢复验证。`projectwrapper.PublishExecutable` 提供固定摘要和 PE 架构校验的独占预置。当前仍是内部编排，Windows Agent/API、真实特权 SCM 生命周期及恢复接口的控制面接入尚未完成；不扩展公开支持矩阵。见[Windows 服务切换验收](../acceptance/PDR-06-windows-service-switch.md)。

systemd 运维补充：固定版本环境已通过 TLS 注入和原生升级/重启验收；当前启动实例的日志查询已接通，读取前后复查运维权限并在 Agent 端脱敏，见[日志验收](../acceptance/PDR-10-service-logs.md)。新增发布前只读目标检查，不通过时保持排队状态；systemd 版本保留和应用数据目录已接入，见[版本保留](../acceptance/PDR-05-service-retention.md)和[数据持久化](../acceptance/PDR-05-service-data-directory.md)。服务启停、重启及独立操作记录已接入并通过真实 TLS 验收，见[服务操作验收](../acceptance/PDR-10-service-operations.md)。环境准备仍在实施。

systemd 闭环补充（2026-11-19）：已接通固定计划、当前审批复查、跨模式资产互斥、持久化任务、TLS Agent、服务组可读制品交接、健康失败回退、只读终态核实和运行详情。服务历史制品回退使用新计划与当前配置。见[服务发布闭环验收](../acceptance/PDR-05-systemd-agent-deployment.md)。下列早期批次的“尚未接入 Agent”状态由此补充覆盖；Windows/IIS/Compose 完整链路仍待完成。

服务操作持久化补充（2026-11-19）：platform/projectsystemd 的内部日志已在调用服务前固定意图，完成后记录结果；相同请求返回历史回执，未知操作阻断后续变更。真实发布/回退的 11 次服务动作、调用进程强杀及容器重启后的历史去重已验证。尚未实现未知占用解除、远端执行隔离或完整发布状态机，见[服务操作日志验收](../acceptance/PDR-04-service-operation-journal.md)。

发布目录交接补充：`platform/projectpublish` 已将 root 私有候选复制为 root 所有、服务组可读且不可由应用改写的独立副本，固定项目/单元/数字账号绑定并拒绝额外 POSIX ACL。真实 UID/GID、进程强杀恢复及制品到 systemd 升级/失败回退链路已验证；账户创建、可写数据目录和生产远端编排尚未接入，见[目录交接验收](../acceptance/PDR-05-service-publications.md)。

systemd 基础补充：`platform/projectsystemd` 已实现确定性 unit、配置归属/摘要校验、安装/停止后替换、启停、开机启用及超时后显式状态核对。真实 systemd 257 的 Go/Python 托管、崩溃自动重启、健康失败后恢复旧配置和容器重启恢复已验证；尚未接入 Agent 或生产发布状态机，见[systemd 验收](../acceptance/PDR-05-systemd-services.md)。

Linux 进程基础补充：`platform/projectprocess` 已提供非 root 前台应用启动、回环 TCP/HTTP(S) 就绪检查、取消与进程组清理。真实 Go 候选升级、失败清理和显式回退重启，以及 Python/Node.js 解释器启动已在 Docker 验证；Windows 拒绝分支原生通过。调用方仍需实现生产运行持久化、授权与服务托管，见[前台进程验收](../acceptance/PDR-05-foreground-processes.md)。

Linux 文件执行基础补充：`platform/artifactzip` 已统一控制面与文件适配器的 ZIP 格式规则；`platform/projectfiles` 已实现私有候选目录、可信回执复核及本地文件版本选择（激活/回退、持久化去重、目录锁、修订号比较和中断后显式核对）。Docker 真实文件、进程强杀及上传/数据库/下载衔接通过；尚未接入 Agent/HTTP 写操作、服务生命周期或应用健康判定。见[候选目录验收](../acceptance/PDR-05-file-candidates.md)、[版本切换验收](../acceptance/PDR-05-file-switching.md)。

运行配置补充：已接入发布目录、版本保留目标、systemd/Windows 服务及 IIS 静态/ASP.NET 的专用定义，纳入计划摘要和独立预检检查；仅配置意图，不执行远端写操作。兼容性及验证见[专用配置验收](../acceptance/PDR-01-deployment-definitions.md)。下文基础运行配置章节描述原批次，新增范围以上述补充为准。

测试设施补充：Docker 实验环境已建立并通过模拟契约、真实语言进程、真实 Jenkins 归档及重启持久化检查，见[验收记录](../acceptance/PDR-00-docker-lab.md)。这些是独立测试设施，尚未接入本模块的生产连接器或部署执行器，不扩展公开平台支持范围。

M19 `projectrelease` 独占 `release_projects`、`release_components`、`release_environments`、`release_units` 的写入。F00 继续管理数据库事务和任务租约，M02 管操作权限，M08 管审计。平台自升级及受管 Compose 不进入 M19。

当前提供个人项目、成员协作、配置定义、目标资产关联、环境变量/密钥、基础运行配置、ZIP 制品管理、版本组合、固定计划、控制面预检及单目标只读探测。完整远端预检、发布运行和部署执行尚未实现。管理员也必须为所有者或显式成员，不存在隐式跨项目访问。

试点角色通过 RBAC 分配 `project.manage` 权限。模块使用独立的停用开关：把控制面环境变量 `NT_PROJECT_RELEASE_DISABLED` 设为 `true` 并按正常流程重启控制面后，项目 API、项目 AI 上下文以及后台构建来源核验都会按相同的权限检查拒绝访问。能力响应将适配器标记为 `unavailable`，界面隐藏入口。为 `false` 或未设置时沿用已有角色、项目成员、资产及环境授权。已经发给目标主机的运行仍需按既有回执及隔离流程核实。 PostgreSQL 集成测试覆盖开启时授权管理员可使用项目、停用后同一身份被项目读写和来源后台核验拒绝、各项目能力同步关闭，以及账户信息继续可用。[试点停用回归](../../../backend/internal/application/project_pilot_test.go)

`project.manage` 由管理员通过角色分配。UI 同时检查操作权限及 `projects.manage` / `projects.configure` 能力。通用执行接口 `projects.deploy` 保留 `not_implemented`。具体部署入口按 `projects.files-deploy`、systemd、Windows SCM 与 IIS 等独立能力匹配。

### 已实现的 API

| 方法与路径 | 输入 | 返回与规则 |
|---|---|---|
| GET /api/projects | page，status=active/archived/all，search | items、total；每页 30 项，默认 active；按所有权及成员关系过滤后计数和分页；返回 accessRole |
| GET /api/projects/{id} | UUID | 项目及 accessRole；未授权项目和不存在项目均返回 404 |
| POST /api/projects | slug、name、description | 完整项目；ownerId 来自认证身份 |
| PUT /api/projects/{id} | slug、name、description、version | 更新后的项目；旧版本或归档项目返回 409 |
| POST /api/projects/{id}/archive | version、archived | 归档或恢复后的项目；旧版本返回 409 |

所有接口要求已登录和 `project.manage`，写请求遵循现有 Origin 与 JSON 校验。未知字段拒绝，不能透传 ownerId 等服务端字段。项目标识 2–63 位、以小写字母开头，只含小写字母、数字和连字符；每位所有者内唯一。名称最多 120 Unicode 字符，说明最多 2000 字符。

错误沿用现有约定：400 格式错误，401 未登录，403 无权限，404 不存在或不可见，409 版本或唯一约束冲突，422 输入无效。没有永久删除接口，归档保留记录。

修改与归档在事务内锁定项目行，重新检查当前角色和版本。数据变更和审计一起提交，审计只记录项目 ID 和动作，不复制名称、说明或敏感正文。新增制品/任务后必须在同一项目锁协议下补齐归档与活动任务约束。

### 配置定义接口（schema 112）

页面入口 `/projects/{id}`。所有接口继续要求 `project.manage`，并按下述项目角色控制读写。

| 方法与路径 | 输入 / 输出 |
|---|---|
| GET /api/projects/catalog | 应用类型、技术栈、环境分类、系统、架构和运行方式兼容目录；executionAvailable=false |
| GET /api/projects/{id}/configuration | project、components、environments、units 聚合视图；空集合返回数组 |
| POST /api/projects/{id}/{components,environments,units} | 创建对应配置；返回记录及 version=1 |
| PUT /api/projects/{id}/{components,environments,units}/{childId} | 完整更新对应配置；必须提供该子记录的 version |
| DELETE /api/projects/{id}/{components,environments,units}/{childId}?version=N | 删除配置定义；成功 204；有引用时 409 |

公共字段为 slug、name、description，长度和格式沿用项目规则；标识在同项目同类记录内唯一。组件另含 kind、runtime；环境另含 tier；部署单元另含 componentId、environmentId、targetOS、targetArch、mode。服务端生成 ID、projectId、version 和 updatedAt；未知字段拒绝。

组件支持 Web、后台服务、Worker、控制台、桌面及静态资源，技术栈包括 Node.js、Python、Go、.NET、Java、静态和自定义。环境分类为开发、测试、预发布、生产。目标系统为 Linux / Windows，架构为 amd64 / arm64。

运行方式包含文件分发、systemd、Windows 服务、IIS 静态站点、IIS ASP.NET、IIS 反向代理、一次性或定时任务、Windows 桌面及 Linux Docker Compose。后端目录为前端选项和后端校验的共同来源，例如 systemd 仅适用 Linux，IIS ASP.NET 仅适用 Windows + Web + .NET，静态组件必须使用静态技术栈。架构选项只是部署意图；目录不证明目标资产或运行时版本具备执行条件。

所有配置写操作先锁定项目行，检查所有者/维护者角色并拒绝归档项目。成功的子记录变更递增父项目版本，使旧的项目归档请求产生冲突；子记录更新和删除同时检查自身版本。聚合读取在事务内对父项目加共享锁，避免返回跨多次配置修改的混合视图。

部署单元的组件、环境必须属于同一项目，接口和数据库复合外键共同约束。修改组件类型或技术栈时重验已有部署单元，不兼容时返回 409。被引用的组件、环境禁止删除。不存在或不属于当前项目的子记录及引用返回 404。

审计动作 `project.{components,environments,units}.{created,updated,deleted}` 只记录 projectId 和 id。审计和配置、父项目版本更新使用同一事务，审计失败全部回滚。配置删除尚不涉及远端应用；接入发布历史后需增加保留与活动任务约束。

### 目标资产关联与基础检查（schema 113）

M19 另独占 `release_unit_targets`，只保存关联，不修改 M03 资产数据。`projects.targets` 表示关联及清单检查可用。

| 方法与路径 | 契约 |
|---|---|
| GET /api/projects/{id}/target-assets | current/pageSize/search 分页，使用资产门户的有效授权范围；返回 id/name/host/protocol，不返回凭据、代理或 Agent 标识 |
| GET /api/projects/{id}/units/{unitId}/targets | 当前关联、unitVersion、archived、checkedAt、逐项 checks；ready=false，scope=inventory-only |
| POST /api/projects/{id}/units/{unitId}/targets | assetId、部署单元 version；返回关联 id；当前单元最多 100 项 |
| DELETE /api/projects/{id}/units/{unitId}/targets/{targetId}?version=N | 删除关联，成功 204；资产撤权不阻止项目所有者清理关联 |

所有接口要求 `project.manage` 和项目可见权限，关联及解除要求所有者/维护者。报告另返回 canEdit，查看者为 false。候选列表和检查报告始终使用当前操作人的资产权限，成员不会继承所有者的资产授权；关联时另检查 connect 访问策略，不执行连接或授予 execute 权限。管理员沿用资产门户全范围规则，但仍须有项目权限。

写操作与配置修改共用项目行锁，检查部署单元版本；成功关联或解除均递增单元及父项目版本。归档后禁止变更。数据与 `project.targets.bound/unbound` 审计原子提交，审计仅保留项目、单元及关联 ID。同一单元不能重复关联资产，复合外键禁止跨项目挂接；删除单元同时清理关联。

每次读取报告都重新检查资产启用状态、当前授权（含部门、资源组和有效期）及访问策略。不可访问时仅返回关联 ID 和通用阻断信息，隐藏资产 ID、名称、主机和协议。资产软删除不会移除关联历史。权限服务或数据库错误会使整个请求失败，不返回伪造的检查结论。

基础报告只证明请求检查时的清单与授权状态，页面每 15 秒刷新并提供手动重新检查。系统/CPU 架构、运行时、磁盘/目录权限、服务/IIS 依赖都为待验证；SSH 不等于 Linux，RDP 不等于可部署的 Windows Agent。Telnet 通道被阻断，执行器尚未开放，任何报告均不能变为就绪，也不保存为可复用的部署凭证。资产、授权和策略可在请求后改变，未来执行前必须重新检查。

当前没有远端探测、部署目录、运行账户、凭据选择或资产配额规划；这些应在受控执行器和完整预检接入后继续实现。

### 成员与角色（schema 114）

M19 独占 `release_project_members`；所有者仍来自 `release_projects.owner_id`，不作为可编辑的成员记录。项目初始仅所有者可见，添加成员即对指定账号开放，不自动向部门或角色内其他账号开放。

| 操作 | 所有者 | 维护者 | 查看者 |
|---|---|---|---|
| 查看项目、配置及目标报告 | 是 | 是 | 是 |
| 修改项目资料、组件、环境、部署单元、资产关联 | 是 | 是 | 否 |
| 管理成员、归档/恢复项目 | 是 | 否 | 否 |
| 实际部署 | 未实现 | 未实现 | 未实现 |

上述角色与全局 `project.manage` 取交集。该全局权限表示模块入口和创建自己项目的权限，成员关系进一步限制共享项目操作；仅被添加为成员而未获模块权限的账号不能访问。资产相关能力还与当前操作人的资产授权、有效期和访问策略取交集。

| 方法与路径 | 契约（仅所有者） |
|---|---|
| GET /api/projects/{id}/members | items(userId/username/role/enabled)、项目 version、archived；不包含所有者记录 |
| POST /api/projects/{id}/members | 完整 username、role=maintainer/viewer、项目 version；只添加现有启用账号，重复返回 409 |
| PUT /api/projects/{id}/members/{userId} | role、项目 version；只能修改已有成员，不能设置 owner |
| DELETE /api/projects/{id}/members/{userId}?version=N | 移除成员；成功 204；归档时仍允许撤权 |

成员最多 100 人。无用户目录搜索接口、无自动角色分配、无邀请消息、无所有权转移；所有者不能添加或移除自身。新增成员的账号查找在所有者权限检查之后进行。归档禁止新增成员和角色变更，保留撤权入口。

成员变更与配置写入共用父项目行锁；获取锁后再查成员关系，确保等待中的写入看到已提交的撤权。成功变更递增项目版本；`project.members.added/updated/removed` 审计与成员及版本变更同事务提交，仅记录项目 ID、账号 ID 和角色。未授权访问返回 404；已有成员试图越过角色权限返回 403。

项目列表、详情和配置返回 accessRole。前端按角色禁用操作，每 15 秒刷新；撤权后成功刷新将移除列表项或隐藏详情。界面缓存不充当授权凭证，每次后端操作都重新校验。成员列表只向所有者开放，查看者和维护者只获得自身项目角色。

发布者、审批者、环境级授权和生产操作权限将在发布/审批流程接入时细化。

### 环境变量与项目密钥（schema 115）

`projects.variables` 开放环境变量和项目内密钥版本引用，不包含进程启动或远端注入。M19 新增三张表：`release_project_secrets`、`release_project_secret_versions`、`release_environment_variables`。复用平台 VaultKey 与 secretbox；不将全局主机凭据授权隐式转换为项目密钥访问权。

| 方法与路径 | 契约 |
|---|---|
| GET /api/projects/{id}/secrets | 成员可读元数据 items(id/name/version/versions)、canEdit；永不返回明文或密文 |
| POST /api/projects/{id}/secrets | 所有者创建；name/value；返回元数据 |
| PUT /api/projects/{id}/secrets/{secretId} | 所有者轮换；value/当前 version；追加版本，名称不变 |
| DELETE /api/projects/{id}/secrets/{secretId}?version=N | 所有者删除全部版本；任意版本被引用时 409 |
| GET /api/projects/{id}/environments/{environmentId}/variables | 成员可读 items、环境 version、canEdit；响应 no-store |
| PUT /api/projects/{id}/environments/{environmentId}/variables | 所有者/维护者按环境 version 原子替换 items；成功 204；空数组清空 |

变量项为 `{name,value}` 或 `{name,secretId,secretVersion}`，二者互斥，引用必须属于同项目且版本存在。items 必须是数组，缺失或 null 被拒绝，显式空数组才清空。固定版本引用不随密钥轮换变化，用户明确编辑引用才能升级。环境级访问控制仍未实现，因此普通值对所有项目成员可见；项目密钥不具备读取明文接口，也不提供远端执行或向 AI 输出密钥的能力。

变量名及密钥名称使用 `^[A-Z_][A-Z0-9_]{0,127}$`，避免 Windows 大小写环境变量冲突。每环境最多 100 项，普通值最多 4096 UTF-8 字节，可为空；每项目最多 100 个密钥，每密钥最多 100 个追加版本，值为 1–16384 UTF-8 字节，允许换行、拒绝 NUL。值不 trim、不插值、不作为 shell 命令执行。请求体分别限制为变量 3 MiB、密钥 128 KiB，以容纳合法值的 JSON 转义；业务层继续检查上述数量和字节上限。

密钥以 AES-GCM 密文保存，AAD 为 `project-secret:{canonical-project-id}:{secret-id}:{version}`。备份密钥校验遍历所有版本，错误密钥、损坏或身份错配均失败；旧 schema 不含此表时兼容跳过。历史版本通过 API 只能追加，不支持覆盖或单独清理；后续制品/发布计划引用也须加入保留保护。

所有写操作共用父项目锁，获取锁后校验成员角色，归档后拒绝修改；变量变更递增环境及项目版本，密钥变更递增项目版本。编辑表单固定打开时的版本，轮询不会覆盖并发保护。审计 `project.variables.updated`、`project.secrets.created/rotated/deleted` 仅记录 ID 和版本，与数据变更同事务提交；不记录变量名称、值或密钥名称/内容。删除未被部署单元引用的环境会级联清理变量，解除对应密钥引用。

### 部署单元运行配置（schema 116）

M19 在既有 `release_units` 增加可空 `runtime_config` JSONB；不增加独立配置版本表，修改使用部署单元 version，并递增父项目版本。`projects.runtime` 表示配置定义可用，`projects.deploy` 仍为未实现。

| 接口 | 契约 |
|---|---|
| GET /api/projects/{id}/units/{unitId}/runtime | 返回 unit、config（未配置为 null）、canEdit、processAllowed、healthAllowed；no-store |
| PUT 同路径 | `{version,config:{process,health}}` 全量替换；所有者/维护者；成功 204 |
| DELETE 同路径?version=N | 清除配置，保留部署单元及资产关联；成功 204 |

读取需要项目成员身份与 `project.manage`，修改需要所有者/维护者；归档后只读。写入与成员变更共用父项目锁，版本冲突返回 409，越权/跨项目子记录遵循既有 403/404。审计 `project.runtime.updated/cleared` 仅包含项目 ID、单元 ID、版本，与数据原子提交。配置、参数和检查路径对项目成员可见，不存入审计；敏感值应使用已有环境密钥引用。

| 运行方式 | process | health |
|---|---|---|
| systemd、windows-service、iis-proxy | 必填独立进程定义 | none/tcp/http |
| task、desktop | 必填独立进程定义 | 仅 none |
| iis-static、iis-aspnet、docker-compose | 必须 null，由专用托管配置启动 | none/tcp/http |
| files | 必须 null | 仅 none |

process 包含 executable、arguments、workingDirectory、startTimeoutSeconds、stopTimeoutSeconds、runTimeoutSeconds。程序与参数分离，参数为有序数组，不拼接 shell 或自动展开；空字符串参数原样保留。Node/Python/.NET/Java 可显式指定解释器并将入口文件放入参数，Go/本机程序直接指定可执行文件。每个路径最多 2048 UTF-8 字节，参数最多 64 项，每项 2048 字节、总计 64 KiB。启动超时 1–3600 秒、停止超时 1–600 秒；仅 task 要求运行超时 1–86400 秒，其他模式必须 0。

路径按目标 OS 校验，不依赖控制面 OS：Linux 使用单斜线开头的绝对路径；Windows 首批使用盘符绝对本地路径，允许中文和空格，不额外添加引号。拒绝相对路径、`.`/`..` 段、控制字符，Windows 另拒绝 UNC/设备路径、备用数据流、通配符、保留设备名和尾部点/空格。此处只验证语法，不证明文件存在、ACL、账户或运行时可用。

health.kind 为 none/tcp/http。none 的其余字段必须为零/空值；tcp 不接受 HTTP 字段。启用检查时端口 1–65535、单次超时 1–60 秒、间隔至少为单次超时且不超过 300 秒、次数 1–60。HTTP 额外包含单斜线开头的路径、tls 和期望状态码 200–399，拒绝完整 URL、查询参数、片段、反斜线及控制字符。定义约定未来由目标执行器在本机回环地址执行 TCP 或 HTTP GET；不跟随重定向，HTTPS 验证证书。当前不发起任何探测，不接受任意主机、认证头、脚本探针，也不将 none 标记为健康。

已有运行配置时，修改单元的组件、环境、OS、架构或运行方式，以及修改引用组件的类型/技术栈，均返回 409，要求先清除运行配置；名称和说明可正常修改。前端编辑和清除确认固定打开时版本，轮询不覆盖未提交表单。

后续仍需服务名称/账户/包装器、IIS 站点/应用池/绑定、Compose 文件、调度和桌面会话等专用配置，并通过真实执行器验证启动、超时和健康语义。此次没有远端部署、服务注册或 IIS 修改。

### ZIP 制品接口（schema 117）

M19 新增 `release_artifacts` 元数据及 `release_artifact_chunks` 内容表。原始 ZIP 按 1 MiB 分块保存在 PostgreSQL，上传为一个事务，不使用可变的个人文件作为发布源。

| 方法与路径 | 输入 / 输出 |
|---|---|
| GET /api/projects/{id}/artifacts | items、canEdit、已用容量和限制；包含固定 ID、版本、组件、声明平台、文件名、SHA-256、压缩/展开大小、条目数和内容可用状态 |
| POST /api/projects/{id}/artifacts | multipart，先 metadata JSON，再 file；metadata 严格接收 componentId、version、targetOS、targetArch、sha256；成功 200 返回制品 |
| GET /api/projects/{id}/artifacts/{artifactId}/download | 校验完整分块顺序、大小和 SHA-256 后返回 ZIP 附件；内容缺失或损坏返回 409 |
| DELETE /api/projects/{id}/artifacts/{artifactId} | 删除固定 ID 的元数据及全部分块；成功 204；不提供更新/覆盖接口 |

全局 `project.manage` 与项目角色取交集。所有者/维护者可上传和删除，查看者可列举、下载。归档禁止写入，保留成员下载权限。上传先鉴权再读正文，提交时在父项目锁内重新鉴权；下载也在父项目共享锁内重新检查权限。上传、下载、删除均记录事务审计，只含必要 ID、摘要和大小，不复制包内容。上传/删除提升项目版本；有制品的组件禁止删除。

同组件、版本、声明 OS、声明架构唯一，重复上传返回 409。版本 1–64 位，以字母/数字开头，其后允许字母/数字、点、下划线和连字符。内容以固定制品 ID 和摘要标识；删除后标签可重用，未来发布计划不得只用标签定位内容。schema 118 已提供部署单元固定引用和引用中删除保护；发布计划快照及保留策略尚未实现，不能视为 PDR-02 全部完成。

单包最大 32 MiB、展开总量 128 MiB、2000 条目；每项目最多 100 个/256 MiB，全实例制品元数据容量限额 2 GiB。丢失内容的记录仍占配额。上传/下载使用既有重任务额度，繁忙返回 429。项目锁后取得全局配额事务锁，避免并发超额；成功事务整体保存元数据、分块和审计，失败不残留。

只接受普通单卷 ZIP（Store/Deflate），不接收 ZIP64、自解压或加密包。解析前限制中央目录数量及长度；逐文件流式读到丢弃器检查实际展开量和 CRC，不落盘解压或运行。拒绝绝对路径、回退段、反斜线、Windows 设备名/备用数据流/非法尾部、无效 UTF-8、大小写冲突、重复路径、文件与目录冲突、链接及特殊文件；至少包含一个普通文件。浏览器计算 SHA-256，后端独立计算并核对。

平台字段只接受 linux/windows、amd64/arm64，由上传者声明；schema 119 已增加 PE/ELF 文件头证据及明确冲突阻断（见下文）。这不证明 Node.js、Python、Go 等应用的依赖兼容。未来平台预检及执行器必须另行核实，不可仅凭声明或文件头报告通过部署预检。

完整备份包含制品分块及逐块对象摘要，恢复和隔离后永久对象复验都覆盖制品；仅控制面备份保留元数据、排除分块，列表显示内容缺失并禁止下载。schema 117 前恢复在迁移前兼容不存在的制品表；schema 117 起缺表视为损坏。内容恢复后下载还会核验整个 ZIP 摘要。

### 部署单元固定制品（schema 118）

`release_units.artifact_id` 可空，旧部署单元升级后不自动选择制品。每个部署单元可以选择一个制品；多个单元可共享同一个制品。制品 ID、项目、组件、OS、架构组成复合外键，数据库层拒绝跨项目、跨组件或不匹配平台的引用及删除被引用制品。此字段代表期望部署输入，不代表已经发布的版本。

| 方法与路径 | 输入 / 输出 |
|---|---|
| GET /api/projects/{id}/units/{unitId}/artifact | unit（含 version、artifactId）、artifact（未选择为 null）、canEdit；制品含固定 ID、摘要及内容可用状态 |
| PUT /api/projects/{id}/units/{unitId}/artifact | artifactId、sha256、version；当前单元版本必须匹配，核对同项目/组件/平台并读取内容验证摘要；成功 204 |
| DELETE /api/projects/{id}/units/{unitId}/artifact?version=N | 解除引用，保留文件；成功 204；内容缺失或损坏也可解除；归档禁止修改 |

沿用 `project.manage`、所有者/维护者可写及查看者只读。写入先锁项目并检查当前权限和单元版本，制品删除也遵循相同锁序。并发选择只允许同版本的一次提交；选择/删除竞争只可能选择成功且删除冲突，或删除成功且选择返回不存在。写入及解除与单元/项目版本、审计处于同一事务。选择时使用重任务额度，检查原始字节 SHA-256；这只是本次选择时的完整性验证，未来执行器仍须在执行前复验。

制品列表及详情增加 `referenceCount`（当前部署单元引用数），前端对引用中制品禁用删除；后端外键仍为最终约束。直接更换引用会释放旧制品的该单元引用，解除或删除单元也会释放引用，但不会删除制品。更换单元的组件、环境、OS、架构、运行方式，或更改其组件类型/运行时之前，必须解除制品引用；已有运行配置的限制仍独立生效。

前端在开始编辑或打开解除确认时固定单元版本，轮询不替换未提交版本。候选列表只显示相同组件和声明平台、内容可用的制品；保存提交完整 ID 和摘要。选择成功后刷新单元、项目和制品引用计数，不触发目标连接。

完整备份恢复保留固定引用及制品内容；控制面恢复保留固定引用但缺少内容，仍禁止删除该制品。用户需完整恢复、选择其他可用制品或显式解除引用，不能因缺失内容自动清理引用。尚未支持发布计划/历史回滚版本的引用保护、版本组合和自动清理策略，后续必须在此基础上扩展。

### 文件头平台检查（schema 119）

新增 `release_artifacts.platform_report` 可空 JSONB 字段，旧记录为 null（未检查），不会在升级时自动扫描或伪造成功结果。上传时生成 v1 报告并拒绝冲突；选择制品时重新读取原始 ZIP、核验摘要并重新检查文件头，不信任旧报告。成功选择在同一事务中更新报告、单元引用及版本；未配置执行器时仍不产生部署行为。

`POST /api/projects/{id}/artifacts/{artifactId}/inspect` 接收空 JSON 对象，所有者/维护者可重新检查，查看者只读，归档禁止写入；使用重任务额度。旧制品的冲突报告可以保存并返回 200，供成员处理，但不更改原文件、声明平台或已有单元引用。写报告、项目版本和 `project.artifacts.inspected` 审计原子提交；审计只含 ID、摘要及汇总状态，不复制文件名或逐文件证据。

| 报告状态 | 含义与处理 |
|---|---|
| null | 尚未检查；不推断旧包正确。选择时仍必须执行当前检查 |
| headers-match | 已识别原生文件头与声明无冲突；不代表能运行、健康或已通过资产预检 |
| no-native-evidence | 未识别原生头；脚本、静态文件、嵌套包等不能据此确认平台 |
| needs-review | 包含托管 PE、原生扩展名但无法识别的文件、窗口外 PE 头或非普通可执行文件类型；允许保存定义，必须保留未知状态 |
| conflict | 存在明确系统/机器架构冲突、当前范围不支持的机器/ABI，或识别到无效原生头；上传及选择返回 422/`artifact_platform_conflict`，提示首个冲突路径 |

扫描 ZIP 的全部普通文件（不只入口），逐文件流式读取并保留最多 64 KiB 前缀；不解压落盘、不调用加载器、不执行文件。继续执行完整 CRC、展开量和路径安全检查。只分析头字段，不解析符号表或加载代码。报告保存统计、首个冲突及前 50 条证据，超过 50 条只截断显示，判定仍覆盖全部文件。

首批原生支持范围为小端 amd64/arm64。普通 GUI/Console PE 按机器字段对照 Windows；ELF 可执行/共享对象的 System V 或 Linux ABI 标记按 ELF/Linux 候选对照，其他 ABI 不在当前范围。ELF 通用 ABI 标记不证明 Linux 系统库、动态加载器或 CPU 指令集兼容。包内其他平台/架构的原生文件同样触发冲突，当前不自动判断哪个文件会被加载，也不支持混合平台包的忽略清单。

发现 CLR 目录的 PE 标记需复核，不根据外层机器字段推断 AnyCPU、Windows 专属或托管依赖兼容。尚未解析 CLR 标志、ReadyToRun、P/Invoke 依赖。超过检查窗口的 PE 头、Mach-O/WASM/其他格式及嵌套归档也没有完整识别能力；未知绝不记为原生头匹配。

制品列表展示状态，展开后查看统计、文件格式/机器架构/原因；重新检查可用于旧记录。固定引用候选排除已知冲突，已有引用若检查发现冲突则保留并显式警示，不静默解绑。完整与控制面备份都保留报告，但控制面恢复缺失的文件依旧不可选择；报告不能替代原始内容。

格式依据：[Microsoft PE Format](https://learn.microsoft.com/en-us/windows/win32/debug/pe-format)、[ELF gABI Header](https://gabi.xinuos.com/v42/elf/02-eheader.html)。采用上述字段作为有限证据，不把文件头解析等同于加载器验证。

### 不可变版本组合（schema 120）

能力 `projects.versions` / `immutable-artifact-set-v1` 提供 GET/POST `/api/projects/{id}/versions`、GET/DELETE `/api/projects/{id}/versions/{versionId}`。沿用 `project.manage`、当前项目成员角色和父项目锁；所有者/维护者可创建删除，查看者及归档项目只读。名称为 1–64 位 ASCII 版本标签，项目内不区分大小写唯一；说明最多 2000 字符。不提供更新接口。

组合内每个组件的同一 OS/架构只能出现一次，支持同组件的多个平台产物和多个组件。创建传入制品 ID 与 SHA-256；后端从本项目读取其组件/平台，拒绝重复元组、跨项目、摘要不符、缺失/损坏内容及原生头冲突。每个项目最多 100 个组合，每组合 1–32 条，压缩总计最多 128 MiB、展开总计最多 256 MiB；逐个复验文件，使用共享重型操作限流，不将所有制品字节同时保存在业务集合中。

清单格式为 `{"version":1,"items":[{"componentId":"…","targetOS":"…","targetArch":"…","artifactId":"…","sha256":"…"}]}`。先按组件 ID、OS、架构的字符串顺序排序，再以 Go encoding/json 的固定结构字段顺序生成紧凑 UTF-8 JSON（无尾随换行）并计算 SHA-256。UUID 使用数据库返回的小写规范值。名称、说明、上传标签、报告及内容可用状态不参与摘要；同样制品集合的不同选择顺序得到相同摘要，制品 ID 或摘要变化则得到不同组合。

`release_version_items` 通过组合/项目复合外键与制品/项目/组件/平台/SHA 复合外键固定内容归属。制品引用数为部署单元和组合条目之和，二者均阻止删除。删除组合仅释放自身条目，其他组合和部署单元引用保持不变。schema 121 的单元计划已通过外键保护版本组合；历史运行引用和自动保留仍待接入，不声明已完成完整生命周期保留策略。

创建中报告更新、组合/条目插入、项目版本和 `project.versions.created` 审计同事务；删除与项目版本、`project.versions.deleted` 同事务。审计不包含说明正文。父锁序列化创建与删除、成员变更、归档；重复名称返回 409，竞争删除不能留下悬空引用。不可变定义按固定 ID 删除，无可覆盖的编辑版本。

详情返回固定清单及摘要，同时展示当前制品可用状态和文件头报告。读取时重建并核对清单摘要；不下载或重新读取制品内容，也不声称文件未损坏。完整/控制面备份均保留组合、清单及引用；控制面恢复缺失字节仍显示固定组合并保持删除保护，不能用于创建新组合。

前端“版本组合”支持创建、列表、详情及删除，选择时排除内容缺失/已知冲突并禁用同元组替代项。保存不修改部署单元，不捕获环境配置/密钥/资产，不执行部署。未知或需复核制品可以作为版本定义，但不能据此通过部署预检。验收见 [版本组合](../acceptance/PDR-02-versions.md)。

### 单部署单元计划快照（schema 121）

能力 `projects.plans` / `single-unit-snapshot-v1` 提供 GET/POST `/api/projects/{id}/plans`、GET/DELETE `/api/projects/{id}/plans/{planId}`。第一批计划为不可变 `draft` 定义，不提供编辑、提交审批、远端预检或发布接口；控制面预检见 schema 122；`ready` 始终为 false。项目内名称不区分大小写唯一，每项目最多 100 个计划。后续任何执行流程必须另外验证授权、内容、资源状态、审批、锁和执行器能力，不能因计划已保存而直接运行。

创建选择一个部署单元和一个固定版本组合；组合必须包含单元当前引用的相同组件/OS/架构制品。请求携带组合摘要与组件、环境、单元版本；父项目锁内检查所见版本，过期返回 409。要求至少一台、最多 100 台已关联且当前可访问的资产，以及运行模式所需的基础运行配置（files 可无基础配置）。逐台通过既有资产授权及访问策略复查，但不将授权等同于部署通道验证。重新读取实际使用的制品，验证 SHA、ZIP 与平台文件头；组合中其他条目保持引用保护，不纳入本单元的执行范围。

快照版本 1 包含项目 ID、组合 ID/摘要、完整组件/环境/部署单元定义、运行配置、有序普通变量及固定密钥版本引用、所用制品 ID/SHA、按资产 ID 排序的目标关联 ID/资产 ID。变量按名称排序，配置更新时间统一为 UTC；以 Go 固定结构字段顺序 JSON 编码计算 SHA-256。快照不包含密钥明文、密文、资产地址或连接凭据；普通变量仍按其定义保存明文。单个编码快照限 900 KiB，数据库 JSONB 文本限 1 MiB。审计仅记录计划 ID、项目 ID 与摘要。

读取时验证持久化快照摘要，并重新采集当前项目配置进行比较。`configurationChanged` 表示组件、环境、单元、运行配置、变量或目标关联发生变化；旧快照保持不变。轮换密钥不改变既有版本引用，故不单独造成配置变化；更改环境引用会产生变化。此比较不覆盖资产地址/凭据变化、文件字节损坏、目标主机漂移或项目外授权变化，不能替代执行前预检。

计划详情的资产信息按当前访问权限复查。无授权目标的快照中 assetId 被移除，目标详情只保留不含资产信息的关联 ID；`snapshotRedacted=true` 明确摘要对应服务端完整快照。项目查看者可看计划定义，但不继承创建者资产权限。读取失败不会返回未脱敏快照；缓存响应为 no-store。

`release_plans` 对版本组合 ID/项目/摘要、原组件、环境和单元建立外键；`release_plan_targets` 固定资产，`release_plan_secret_refs` 固定密钥版本。修改或解除当前配置引用不自动释放计划引用，不能删除其依赖；删除 draft 定义才清理自身引用。版本组合列表展示计划引用数。未来非 draft 状态和历史运行需独立保留规则，当前未实现运行历史。

创建、引用插入、项目版本递增和 `project.plans.created` 审计同事务；删除及 `project.plans.deleted` 同事务。父锁序列化创建、配置变更、归档及组合删除，审计失败全部回滚。查看者不可写，归档不可创建删除；维护者在失去资产权限后仍可删除计划定义以清理失效引用。完整及控制面恢复均保留快照及保护关系，控制面恢复不补回制品字节。

前端部署单元“发布计划”入口提供当前单元计划列表、创建、快照详情与删除；明确标注仅定义、配置变化、无授权资产隐藏和执行未开放。基础快照尚无服务/IIS 专用配置、部署脚本方案版本、审批绑定或执行身份。见 [计划快照验收](../acceptance/PDR-04-plan-snapshots.md)。

### 控制面预检报告（schema 122）

能力 `projects.preflight` / `control-plane-v1` 提供 GET/POST `/api/projects/{id}/plans/{planId}/preflight`。POST 只接收 snapshotSha256，校验调用者看到的固定快照摘要；所有者/维护者可运行，查看者只读，归档项目不可运行。接口沿用严格 JSON、Origin、模块权限、父项目锁和重型操作限流。它不建立远端连接，不执行脚本，不将只读数据库检查冒充主机预检。

检查项如下：

| 范围 | 当前检查 | 限制 |
|---|---|---|
| 快照和配置 | 快照摘要/结构、当前配置比较、版本组合与所用制品绑定 | 快照损坏或请求摘要过期直接返回 409，不创建伪报告；配置变化记录 blocked |
| 基础定义 | 单元兼容定义、基础运行配置、变量格式 | 不证明服务/IIS 专用部署方案完整或能够启动 |
| 固定密钥 | 按快照固定版本读取密文，使用当前 VaultKey 与绑定 AAD 解封，立即清空明文字节 | 只记录存在/可解封与否，不输出明文、密文、密钥 ID 或解密异常细节 |
| 制品 | 重新读取当前固定制品、SHA/元数据、ZIP 路径/CRC/展开限制、PE/ELF 头证据 | 缺失/损坏/冲突为 blocked；无原生证据或需复核为 unknown；文件头通过不等于主机兼容 |
| 目标 | 检查发起人的当前资产授权、访问策略、库存协议 | 无授权可以生成阻断诊断；不继承计划创建者权限。SSH/RDP 登记不证明通道可用，Telnet 阻断 |
| 尚未实现 | 目标系统/架构、运行时、目录权限/磁盘/服务/IIS、脚本与回滚方案、审批、执行器及资源锁 | 明确 unknown 或 blocked；ready 始终为 false，无可部署成功状态 |

历史记录绑定计划 ID、项目 ID、快照 SHA、检查人和检查时的项目版本。checkedAt/expiresAt 由数据库生成，参考时效 5 分钟；GET 计算 expired、contextChanged（当前项目版本不同）与 checkedByMe。项目版本变化采用保守失效，可能包含其他配置变化；报告写入不递增项目定义版本。时效内也不构成准入凭证，后续执行必须重新验证内容、授权与外部状态。

每计划仅保留最近 10 次。生成、限量清理与 `project.plans.preflighted` 审计同事务，审计失败恢复原历史集合；并发由项目父锁序列化，避免超限或和计划删除形成孤立记录。单次编码证据上限 220 KiB，数据库 JSONB 文本上限 256 KiB；错误的数据库/上下文操作中止事务，不伪造成功诊断。删除 draft 计划时级联清理这些诊断记录，审计记录仍按审计模块策略保留；未来正式运行证据需独立保留规则。

历史报告不保存资产名称、地址、连接凭据或变量正文。返回报告时，对当前读者重新检查每个资产；无授权时移除资产 ID，隐藏该资产的历史检查项并替换为当前不可访问提示。当前名称/地址另行返回，不作为历史证据。其他成员的历史检查明确标识检查人不同，不可复用其授权；只在单次响应内缓存资产授权结果，避免 10 份历史重复查询。所有响应 no-store。

GET 历史不会再次读取文件、解封密钥或验证完整快照；只有重新运行预检才生成新证据。恢复备份后保留原始时间和检查人，不将旧报告标为当前可用；控制面恢复缺少制品内容时，重新预检记录内容阻断。报告始终不可用于执行，也不代表审批通过。

前端计划详情新增预检区：运行、刷新、历史选择、时效/项目变化/其他检查人标记、总项和目标明细及平台证据；显示“不可部署”。报告明细可折叠，固定计划快照仍单独展示。见 [控制面预检验收](../acceptance/PDR-04-control-plane-preflight.md)。

### 部署执行协议草案

`backend/internal/platform/projectrunner` 已实现 `project-runner.v1` 的只读 `probe.host` 报文与状态处理基础；详细字段、信任边界、摘要算法及接入要求见[协议说明](../../../backend/internal/platform/projectrunner/README.md)，验证见[协议基础验收](../acceptance/PDR-03-protocol-foundation.md)。请求和回执最多 16 KiB，拒绝重复字段、大小写别名、未知字段、null 和越界数值。单次授权同时绑定请求摘要、项目/计划/目标/身份及租约代次；计划摘要不能替代完整请求摘要。

状态处理覆盖发送前取消、发送后取消/断线进入 unknown、有效回执完成和拒绝旧代次回执。它是不可变值转换库，不提供数据库 CAS、去重、认证、远端锁或网络连接；调用者必须先持久化 running 再发送，未知结果保留冲突阻断。没有新增 API/页面/数据库迁移或运行能力开关，schema 122 和能力版本 102 保持不变。

以下完整执行信封仍为后续设计，未实现字段不能在当前协议中传入；配置定义接口不消费这些信封，也不会发出远端命令。

执行信封规划字段：protocolVersion、runId、targetId、stepId、projectId、planDigest、artifactDigest、actorId、authorizationScope、leaseEpoch、deadline、operation、typedParameters、credentialReferences。

回执规划字段：executionId、leaseEpoch、state、exitCode、evidence、logCursor、startedAt、finishedAt、reconcileRequired。不能将“请求已接收”作为“执行成功”；凭据不得作为普通参数或日志发送。

步骤状态规划为 queued → running → succeeded/failed/cancelled/unknown。只有明确未发送的步骤可以确定取消；远端命令已发送但无法确认结局时标记 unknown。核对结果保留为新证据，不删除原始未知记录。

租约失效除了拒绝旧 Worker 写数据库，还需要目标 Agent 的代次校验与远端执行锁。纯 SSH 无法证明远端停止时，保留 unknown 和冲突阻断。不能以“数据库锁已释放”为理由启动第二次有副作用的操作。

首期采用 Linux SSH 及专用 Windows Agent 的适配方向；Windows Agent 的认证、包装器选型、进程控制和 IIS 写操作仍需验证。WinRM/OpenSSH 后续按需求增加，不在本次提供虚假的通道支持。

### 内部探测运行持久化（schema 123）

`ProbeStore` 实现单固定资产、单只读探测步骤的持久化接口，由应用层接入操作审计；没有注册 HTTP 触发入口或后台执行 worker，网络适配见下方 schema 124 小节。它不创建部署任务，也不会把现有控制面预检报告升级为可部署证据。schema 123 新增 `release_probe_runs`、`release_probe_steps`、`release_probe_events`，M19 共二十张表；能力版本仍为 102。

`Enqueue` 必须由项目所有者或维护者发起，并通过调用方提供的当前身份、模块权限、资产授权及访问策略复查。请求限定计划 ID、快照 SHA、固定资产和 UUID 幂等键；计划必须未漂移且包含该资产。相同项目/发起人/幂等键及参数返回原运行，改变参数冲突；不同项目或身份不共享幂等记录。每项目最多 1000 条，历史自动保留策略未开放。

排队、运行及未知步骤通过资产上的部分唯一索引实现跨项目冲突保护；它只是控制面占用，不是 Agent 远端锁。每条运行保护原计划，间接保留固定版本、制品和密钥引用；终态也不释放历史引用。后续保留/删除接口必须单独设计，不能删计划级联抹掉运行证据。

`Begin` 只允许原发起人，重新核对项目、目标权限和计划配置，校验可信接入方提供的执行器能力。数据库时钟生成 1 分钟请求窗口，创建固定请求 ID、单次代次 1 和随机领取令牌；在同一事务内写入 running、请求摘要、状态事件和操作审计，提交成功才返回分发信封。当前不支持续租或重新分发同一运行，代次 1 不能作为跨运行/恢复的远端 fencing token。

`Complete` 校验领取令牌、执行器身份、原发起人的当前权限、完整请求绑定与当前时效，再用 `projectrunner` 状态处理校验完成证据。重复的同一已完成回执在当前权限仍有效时返回成功，不重复事件；不同或迟到回执不能覆盖终态/未知。证据、摘要、完成状态和审计一起提交；任何失败全部回滚。仅保存结构化只读探测结果，不存脚本输出、变量正文、密钥、资产地址或连接凭据。

`Cancel` 需要当前项目编辑权；归档和资产撤权后仍允许清理。排队取消释放控制面占用，分发后取消仅记录 unknown 并保留占用，不声称远端已停止。`Expire` 使用数据库时间，10 分钟未分发的排队记录取消，过期运行变为 unknown，绝不自动重新排队。周期调用已在 schema 125 接入，见下方过期维护小节；未知结果核对仍待实现。

所有常规方法自主管理事务，拒绝嵌套事务。项目锁先于运行/步骤行锁；分发、完成、取消和过期检查串行化。`Get` 同时检查项目与目标当前权限，无目标权限时返回拒绝且不给记录；它返回内部对象，不是可直接序列化的前端 DTO，未来 UI 需要独立脱敏、分页及能力控制。

恢复隔离已接入现有 `QuarantineRestoredState` 的离线事务：排队记录取消，运行记录改为 unknown，已有未知与终态保持；事件与操作审计失败会回滚整次隔离。完整和控制面原始备份保留运行、步骤和事件，真正恢复需经过应用层隔离，不可直接启动旧工作。恢复后仍无自动重试、释放未知占用或删除历史的入口。

验收见[运行持久化](../acceptance/PDR-03-probe-persistence.md)。日志和未知结果核对流程仍待接入。

### 受认证的内部只读探测（schema 124）

M05 复用既有设备凭据认证的 TLS WebSocket/yamux 通道，增加 `project-probe.v1` 子流；应用内部 `runProjectProbe` 组合 M19 运行记录与 M05 通道。本批通道交付时没有注册探测 HTTP 入口或周期 worker，能力版本为 102；后续管理入口和过期维护见下文。现有控制面预检继续显示不可部署。

Agent 是转发网关，`assets.agent_id` 只说明流量经过它，不能证明资产就是 Agent 本机。新增 `agent_gateway_configs.probe_asset_id/probe_asset_version/probe_binding_version`，由管理员内部绑定方法检查 `identity.manage`、当前资产访问策略、乐观版本并在同一事务写审计；一个资产仅能绑定一个 Agent。Agent 本地必须另行设置 `probeAssetId`，默认不启用。握手要求本地 ID、服务端绑定和登记平台一致；资产版本改变、解除绑定或恢复隔离后必须重新确认绑定。绑定变化递增连接代次并关闭旧连接。

发送前与回执入库前检查当前设备凭据、连接代次、绑定版本、资产版本、项目角色、身份及资产访问策略；等待期间每 500 毫秒复查，失败关闭流。请求不含目标地址、路径、脚本或变量，只允许 `probe.host`。连接代次独立于请求的单次 leaseEpoch；长度前缀在分配内存前限制为 16 KiB，消息拒绝重复/未知字段。服务端每连接最多 4 个并发探测，Agent 每连接缓存最多 128 个未过期请求 ID 防止重放。

采集只读取本机运行平台及服务管理器：Linux 检查固定 systemd 运行目录，Windows 仅请求 SCM CONNECT 并检查系统 PowerShell 下 WebAdministration/IISAdministration 目录。没有子进程、网络下载或任何服务/IIS 修改。成功表示只读采集完成，不表示部署要求已满足，也不验证 Node.js/Python/Go 运行时版本。Windows Agent CLI 仍因私有 ACL 安装未完成而禁止运行；当前仅采集库的 Windows 本机测试与二进制编译通过，不能宣称 Windows Agent 端到端上线。

`Begin` 仍先提交再分发；任何分发后通道/权限/回执错误，通过仅持有正确领取令牌可调用的 `Interrupt` 将 running 转为 unknown，保留资产占用并写审计。该清理不依赖已经撤销的发起人权限，也不接受用户请求；清理事务失败仍返回错误，保留 running 等待过期扫描/核对。未知和终态不接受迟到覆盖。恢复隔离撤销设备并清空绑定，不恢复旧通道或重放请求。缓存和连接代次都不是持久远端锁，不能复用于有副作用的部署。

验收与复验见[通道验收](../acceptance/PDR-03-agent-probe-channel.md)。后续绑定管理入口见下节，探测运行触发、调度与恢复核对仍未开放。

### Agent 本机资产绑定管理（能力版本 103）

在“接入管理 → Agent 网关 → 本机探测绑定”提供查询、资产选择、重新确认与解除操作。schema 仍为 124；新能力 `agents.probe-binding` 只声明管理入口可用，不改变 `projects.deploy` 状态。

`GET /api/admin/agent-gateways/{id}/probe-binding` 返回绑定版本、绑定存在性、设备撤销状态、检查时间以及经当前权限过滤的资产摘要；状态为 unbound、awaiting_agent、ready、stale、asset_unavailable、unsupported 或 revoked。ready 只代表当前只读通道可用。不可访问的资产隐藏 ID、名称、地址和版本；不返回设备凭据、连接代次、领取令牌或请求信封。响应禁止缓存。

同路径 `/assets` 提供分页搜索候选，先按当前授权和启用资产过滤，再逐项检查当前访问策略；返回 ID、名称、地址、协议和版本。total 是策略过滤前的已授权清单总数，允许空页，页面据此说明。绑定写入时仍会重新检查，候选结果不能作为授权证明。

`PUT /api/admin/agent-gateways/{id}/probe-binding` 接受明确提供的 assetId（空字符串表示解除）、version、assetVersion、confirmSameHost、password、totp。绑定需管理员确认“该资产就是 Agent 本机”，并提交所选资产的当前版本；拒绝缺省/null 资产字段以避免误解除。通过既有安全事务检查当前会话、Origin、管理员权限、密码及新的 MFA 口令；不为普通角色增加 identity.manage。资产行锁内再次核对版本，绑定版本使用乐观更新，唯一约束阻止重复占用；审计失败回滚全部变化且不关闭已有连接。成功提交后断开旧 Agent 通道，原终端/传输可能中断，不自动恢复。

已撤销设备不能新建或修改为非空绑定，但允许经相同认证解除，以便释放占用。绑定/解除只改变服务端登记；页面提供 `probeAssetId` 合并片段或移除说明，不接收设备配置全文。Agent 本地配置仍由管理员在主机上维护；未匹配时握手拒绝。Windows Agent 安装入口限制保持。

页面按账号和设备隔离缓存，定期刷新状态，确认弹窗固定所选绑定及资产版本；后台发现绑定版本变化时禁用保存。提交不自动重试，密码及动态口令在保存、失败、取消后清空。验收见[绑定管理](../acceptance/PDR-03-probe-binding-management.md)。

### 探测运行过期维护（schema 125）

`RunProjectProbeMaintenance` 已注册到 `StartBackgroundServices`，与其他后台服务一起暂停、等待退出和恢复。启动/维护恢复后立即扫描，此后每次处理完等待 5 秒；每轮最多 25 条、总上下文 5 秒、单条事务最多 1 秒，同一循环不重叠执行。只清理控制面状态，不调用 Agent、SSH、脚本或部署 API，也不恢复排队分发。进程重启后从头扫描，未到期 running 保持原状态，数据库时限到期才转 unknown。

`ExpiredProbeRuns` 使用数据库语句时间、项目/运行 UUID 键集游标和最大 100 条的端口上限，筛选到期 queued/running；不把已完成和 unknown 记录列为待处理。schema 125 新增 M19 的 `release_probe_expiry_scan` 部分索引，仅包含 queued/running；M19 表数仍为二十，能力版本保持 103。

每条通过 `ExpireAvailable` 先锁项目、再锁运行和步骤，并重新读取数据库时钟及校验持久化请求。使用 SKIP LOCKED 跳过正在被其他操作锁定的记录，保持与 Begin/Complete 的锁顺序一致。多个扫描实例竞争时只有一个提交状态变化及事件，其他实例跳过或读到终态，不重复审计。queued 超时转 cancelled、释放排队占用；running 超时转 unknown、保留资产占用。身份停用、资产停用、项目归档不阻止内部清理。

每条事件、状态和审计独立提交。坏请求或审计失败保留原状态和占用，继续推进游标，后续完整扫描再访问失败/锁定记录；不会因第一页含坏记录就永远阻断后面的工作。处理超时或关闭时回滚尚未提交事务，已提交的其他记录保持。维护管理器等待循环退出后才继续备份/恢复；失败日志仅记录检查、变更、跳过和失败数量，不输出记录正文、请求、凭据或原始数据库错误。

这不是硬实时过期保证：大量积压、锁等待或持续故障会延后处理，失败记录保留供后续核对。不会自动释放 unknown 或重试远端操作；仍须补齐用户运行入口、可见运行历史/日志及未知结果核对流程。验收见[过期维护](../acceptance/PDR-03-probe-expiry-maintenance.md)。

### 环境验证状态

已有可重复运行的只读脚本 `scripts/project-release/probe-windows.ps1`，探测系统、PowerShell、服务管理器读取、IIS 模块存在性和工具存在性。另已增加上述 Go 固定字段采集器；两者均不会安装组件或修改服务。

工具存在不等于运行时版本兼容；服务可读取不等于具有服务修改权限；IIS 模块存在不等于已验证站点发布。部署能力必须在受控测试资产上完成实际操作及恢复后才能开放。

### 下一步

1. 完成 Windows 包装器和 IIS 写操作的隔离测试资产准备，冻结支持矩阵。
2. 变量/密钥及基础运行配置已完成；继续专用服务/IIS 配置、目标资产完整预检、发布/审批角色及环境级授权。
3. ZIP 管理、固定引用、PE/ELF 头证据和不可变版本组合已接入；继续 PDR-02 的完整 ABI/运行时校验、历史运行引用及自动保留规则。
4. PDR-03 已完成只读探测链路、管理员绑定、运行管理页面和过期维护；未知结果核对与只读占用解除已完成；运行事件历史已完成；Windows 私有凭据存储已完成，服务状态处理器与共享循环已完成，机器凭据 ACL 和 LocalSystem 身份校验已接入，继续特权身份读写、SCM 安装和真实生命周期验收，再推进 PDR-04 远端预检、审批和发布状态机。

### 用户探测运行管理（能力版本 104）

`projects.probes` 的 scope 为 `readonly-host-probe-v1`，schema 仍为 125。计划详情提供选择单台目标、创建记录、显式开始、取消或停止等待、分页历史及详情。`projects.deploy` 仍不可用，成功只代表只读采集完成，不构成部署就绪结论。Windows Agent 安装限制保持。

- `GET/POST /api/projects/{id}/plans/{planId}/probe-runs`：按计划读取每页 25 条历史或创建 queued 记录。页号 1–40；项目最多 1000 条。创建接受 idempotencyKey、snapshotSha256、assetId，复用同一意图只返回原记录 ID，不自动开始。查询在项目共享锁事务内完成当前成员检查和资产脱敏。
- `GET /api/projects/{id}/probe-runs/{runId}`：当前权限下的安全详情。明确投影状态、时间、计划摘要、可见资产、只读证据及操作提示，不序列化内部 Request/Receipt、领取令牌、Agent 身份、设备凭据和回执绑定。撤销资产访问时，资产和历史证据隐藏，仍允许项目维护者查询并清理未完成记录。
- 同详情路径 `POST /start`：仅原发起人可开始，实时复查项目角色、归档、配置、目标授权、Agent 绑定/通道；Begin 提交后发送。同步执行最多 15 秒，受既有并发限流保护；失败不会自动重发。发送前失败保留 queued；发送后中断转 unknown 并保留占用。
- 同详情路径 `POST /cancel`：queued 转 cancelled 并释放占用；running 转 unknown 并保留占用，不声称远端停止。允许归档和资产撤权后的维护者清理；查看者不可取消。终态不可重写。

全部入口要求 project.manage；读写均禁止缓存，写请求沿用 Origin 和当前身份校验。操作提示只是 UI 提示，执行端始终重新授权。历史页面和详情每 5 秒读取最新状态，账号/项目/计划隔离查询缓存；查询与写请求均不自动重试。创建响应不明时，同一目标在当前面板内复用请求标识，刷新历史帮助确认持久化结果。本阶段之后的人工核对/占用解除见下节。验收见[运行管理](../acceptance/PDR-03-probe-runs-management.md)。

### 未知结果人工核对（schema 126 / 能力版本 105）

`POST /api/projects/{id}/probe-runs/{runId}/reconcile` 接受固定 snapshotSha256、1–1000 字核对说明 note、明确 confirmReadOnly，以及当前账号 password/totp。新能力 `projects.probe-reconciliation` 的 scope 为 `readonly-reservation-release-v1`。

仅项目所有者或维护者可操作，归档项目仍可收尾；每次必须通过当前资产授权/访问策略、密码及已启用 MFA 的新口令校验。不接受取消、运行中、成功或失败记录；仅允许经过严格请求解码及摘要复验的 `probe.host` unknown，且数据库时钟不早于原执行截止时间。资产不可访问时不能解除，需要先恢复授权或由具有权限的项目维护者处理。

`ReconcileTx` 加入安全复核事务，先锁项目，再锁运行和步骤，按现有锁序写入核对人、时间与说明，新增 `unknown → unknown / reservation_released` 事件及 `project.probes.reconciled` 审计。审计只包含关联 ID 和状态，不复制说明、密码或动态口令。任一写入失败整体回滚。相同操作者、摘要及规范化说明的重复调用幂等，不覆盖已有核对；其他覆盖尝试冲突。密码/MFA 仍会按每次请求检查，已消费口令不能重放。

schema 126 保留二十张表，在步骤上增加核对字段并修改活动资产部分唯一索引：queued/running 或未经核对的 unknown 占用资产；已核对 unknown 退出占用。原状态、原因、请求、领取令牌、截止时间和结束时间保持原样，旧回执仍被拒绝，旧运行不能开始；需要新建记录才能进行新的只读探测。增加核对信息完整性、截止时间和只读操作约束，以及每运行至多一个解除事件的唯一索引。完整与控制面备份都保存核对元数据；恢复不会重新占用已经人工解除的旧探测，也不会恢复运行新请求。

页面展示“结果仍为未知，资产占用已人工解除”、核对时间及当前权限下的说明。说明和核对人标记在资产不可访问时隐藏。确认弹窗固定运行/快照，要求核对勾选、说明及密码/MFA；状态或权限变化时禁止保存，成功、失败、取消均清空密码/口令。此流程只解除只读探测占用，不证明远端进程已终止，更不能复用为部署写操作的强制解锁流程。验收见[人工核对](../acceptance/PDR-03-probe-reconciliation.md)。

### 探测事件历史（能力版本 106）

`projects.probe-events` / `readonly-state-events-v1` 开放运行详情的状态时间线。schema 保持 126，无额外表、索引或写操作。

`GET /api/projects/{id}/probe-runs/{runId}` 在原安全详情中增加 events；事件只含运行内 sequence、fromState、toState、reason、createdAt。`Inspect` 在同一项目共享锁及运行/步骤锁事务中读取当前状态和持久化事件，避免轮询跨快照拼接。事件按数据库 identity 序号排列，时钟回拨不改变顺序；对外重新编号为 1–4，不暴露全局 ID 或其他项目活动量，也没有 JavaScript 大整数精度问题。

当前单次探测最多四个事件：创建、开始、未知结果、人工解除。SQL 最多读取五条以检测越界，拒绝空链、过长链、非法状态/原因组合、链不连续、与当前状态/原因不符或核对标记不一致的记录（409），不截断或补造历史。之后扩展运行状态机时必须同时更新界限和校验规则。

所有当前项目成员可查看状态元数据，仍要求 project.manage；非成员和跨项目运行读取拒绝。资产撤权后仅保留状态过程，资产、探测证据和核对说明继续按原策略隐藏。事件不返回操作者身份、Agent 绑定、领取令牌、请求/回执或自由文本说明，也不根据现有记录猜测取消者。历史列表不附带事件，避免逐页重复查询。

详情每次轮询一起更新状态和时间线。开始事件明确表示已保存请求、准备发送，不等同远端接收；结果未知和人工解除占用分别展示，后者不改变前者。时间线仅是控制面状态历史，远端 stdout/stderr 流尚未实现。验收见[事件历史](../acceptance/PDR-03-probe-events.md)。

### Windows 私有凭据存储基础（schema 126 / 能力版本 106 不变）

新增 `internal/platform/winprivate`，通过 Windows 句柄校验文件所有者、受保护 DACL、普通文件和单硬链接。只接受当前进程账号、SYSTEM、Administrators 的显式完整控制 ACE；不继承、不自动修复现有目录权限。配置路径要求本地固定磁盘绝对路径，拒绝 UNC、设备路径、备用数据流、保留名称及歧义组件；逐级检查祖先目录，并相对于已验证目录句柄打开下一组件。所有最终读写及替换使用句柄，祖先重命名不会将访问导向替代路径；不把共享模式当作目录不可重命名的保证。

新建目录和文件在创建时即携带私有 ACL。独占创建防止注册覆盖配置；轮换写入同目录私有临时文件、刷新后以句柄替换；失败不截断原文件，临时文件也按句柄清理。配置限 16 KiB；本轮没有做断电恢复保证。Linux 继续使用原有 0600 文件、文件和目录同步流程。

Agent 注册配置写入、令牌/配置/初始传输设置读取和 `SaveConfig` 已按平台分流。`Rotate` 在待切换密钥落盘成功后才更新内存，使用与注册相同的 CA、客户端证书、代理及网关鉴权配置；远端失败保留待切换密钥，远端确认后本地提交失败也保留旧内存状态供恢复重试。

当前实现是当前进程账号的存储配置，不是已验收的 LocalSystem/自定义服务账号安装方案。CLI 仍明确拒绝 Windows 运行；服务身份切换、服务二进制保护、SCM 启停/卸载、证书私钥读取策略、Windows 磁盘配置及更新监督器仍需后续完成。未新增公开 Windows 部署能力；验收见[私有存储](../acceptance/PDR-03-windows-private-storage.md)。

### Windows 服务状态处理器（内部基础，公开能力不变）

`cmd/nt-agent/worker.go` 抽出共享重连、设备密钥轮换和更新交接循环，Linux 前台与监督子进程继续使用同一逻辑。新增 Windows 专用 `svc.Handler` 实现，准备阶段只读取私有配置并校验，成功后进入 Running 并启动共享循环。Running 只表示本地初始化完成，可以接收停止命令，不表示已经连接控制面或部署就绪。

状态处理器支持 Stop、Shutdown、Interrogate；不支持暂停、继续或动态改配置，且不使用请求携带的 CurrentStatus。停止取消同一 context 并等待初始化/工作循环返回；重复停止不重置预算。默认启动和停止预算分别为 30 秒。初始化超时取消初始化并进入 StopPending；停止超时仍等待实际返回，不伪造 Stopped，也不靠定时递增 checkpoint 假装清理取得进展。工作循环返回后才退出处理器，由 svc 框架报告终态；异常退出和清理失败返回固定服务错误码。

配置工厂检查受保护 ACL、JSON 未知字段/尾随内容、规范 UUID 和设备密钥格式、传输设置。当前拒绝开发 HTTP、Linux 更新配置、磁盘采集路径以及外部 CA/客户端证书文件，待 Windows 服务身份及相关文件策略验收后再扩展。不接受服务启动参数更换预先固定的配置路径，不执行注册或安装。

处理器尚未接到公开 `svc.Run` 入口，CLI 仍拒绝 Windows 启动。原生 channel 测试验证处理器和真实网络等待取消，不能替代 SCM 注册、服务身份切换、活动会话排空、系统关机、重启恢复及卸载验证。验收见[服务状态处理器](../acceptance/PDR-03-windows-service-handler.md)。

### Windows 机器凭据身份（内部基础，公开能力不变）

新增 `winprivate.MachineStore` 供未来提升后的安装器和 LocalSystem 服务共用。每次读写重新检查进程令牌：LocalSystem 使用 SYSTEM 所有者；其他调用者必须是已提升的管理员，Administrators 组同时启用、可作所有者且不是 deny-only，使用 Administrators 所有者。不会提权、模拟身份、修改现有 ACL 或接受调用者指定的任意 SID。

机器目录和文件只包含 SYSTEM 与 Administrators 两个显式完整控制 ACE，所有者也只能是二者之一；不包含安装者的个人 SID。校验现已要求完整、不重复的权限主体集合：个人存储是当前账号 + SYSTEM + Administrators（去重），机器存储是 SYSTEM + Administrators。缺项、重复、继承、宽松或其他权限均拒绝。个人存储不能读写机器目录，避免管理员使用普通写入路径时给服务配置加入个人 ACE。既有 helper 创建的完整 ACL 保持兼容；不接管手工删改后的 ACL。

机器存储复用逐级相对句柄校验、重解析点/硬链接拒绝、独占创建和刷新后替换。服务工厂先验证 LocalSystem，再通过机器存储读配置；配置解析与实际身份访问分开测试。未来服务运行在 SYSTEM 时，现有 Agent SaveConfig 使用 SYSTEM 的同一两主体配置，因此不会加入安装者账号；该实际特权持久化测试已经编写，本机因令牌不足跳过。

当前仅选择 LocalSystem 作为后续首个服务验收身份，不代表已发布支持，也不支持通过参数切换自定义/域服务账号。此策略只用于凭据，不可直接作为二进制目录保护方案；二进制及祖先目录防替换、SCM 权限、安装/卸载和恢复策略仍待实现。公开 Windows 启动门禁保留。权限规则及普通令牌拒绝已原生验证；管理员与 SYSTEM 的真实读写/轮换仍待隔离资产验收，见[机器身份验收](../acceptance/PDR-03-windows-machine-identity.md)。

### 环境访问策略与计划审批（schema 127–128 / 能力版本 107–108）

环境增加可选独立访问策略：配置、发布、审批、运维分别授权。生产环境始终要求审批；维护者不能更改环境分类。项目所有者管理策略，查看者仅能获得审批授权。运行配置、变量、目标绑定、制品选择、部署单元、关联组件和计划写入口执行环境鉴权；成员移除/降级同时清除不再适用的授权，重新加入不会自动恢复旧授权。策略及成员变更更新版本，使计划或审批上下文失效。

发布审批提供申请、列表、批准、拒绝和撤销 API 及页面。申请绑定计划 SHA-256、项目版本、申请人和幂等键，有效期 24 小时，每计划最多 100 条。禁止自审；决定与审计同事务。执行消费接口再次检查申请人、独立审批人、账号启用、模块和资产权限、环境动作、摘要、项目版本及有效期。备份恢复隔离提升相关项目版本，保留历史决定但使原审批不可消费。审批不表示预检通过、任务已执行或应用健康。

Compose 原生 CLI 生命周期、SCM 基础及 IIS HTTP 适配器开发记录分别见对应 PDR-05/06/07 验收文档。已登记的原生执行器使用各自的计划路由和能力标识。


### Linux Agent 文件发布（schema 129–130 / 能力版本 109）

新增文件实例、运行及事件表，接入 queued/running/succeeded/cancelled/unknown 生命周期、单资产占用、显式 Agent 本地目录授权、不可变制品传输、持久化租约与版本 CAS、原子 current 路径、当前权限/审批复查、取消、分批过期和恢复隔离。只读核实可确认远端已成功而控制端丢失回执的运行；部分执行仍保持未知及占用。API、配置步骤、资源限制和复现命令见 [文件发布验收](../acceptance/PDR-05-agent-file-deployment.md)。


### 固定构建制品导入（schema 131 / 能力版本 110）

项目来源、固定凭据版本、GitHub Actions/Jenkins 具体构建导入、幂等记录、当前权限复查和来源历史已接入 API/页面。真实实验 Jenkins 制品已通过版本计划进入 TLS Agent 文件发布。手动构建由外部 CI 连接器发起。配置、验收和边界见 [固定来源导入](../acceptance/PDR-08-fixed-source-imports.md)。

### Jenkins 手动构建（schema 132 / 能力版本 111）

新增构建运行表及提交、核对、日志、取消 API/页面。构建请求先持久化再发送，通过固定任务及请求参数关联远端结果；后台仅执行只读核实，恢复后隔离。真实 Jenkins 构建提交、归档导入及运行中取消已通过。配置、限额和故障语义见 [Jenkins 构建验收](../acceptance/PDR-08-jenkins-builds.md)。GitHub 固定源码构建在 schema 141 接入，两套来源均已实际将制品通过 Linux TLS Agent 切换至目标目录。[GitHub 构建与切换验收](../acceptance/PDR-08-github-builds.md)
