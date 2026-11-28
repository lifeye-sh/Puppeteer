# 项目与发布功能核对

2026-11-26 · [进入可点击原型的功能核对页](project-release-ux-prototype.html#coverage) · [界面设计](project-release-ux.md)

从“我的项目”和“项目配置”两个正式入口沿相对导入追踪，共核对 50 个项目发布界面源文件。逐项检查页面、表单、行内操作以及按权限、平台和运行方式显示的操作。按用户任务整理为 57 组，均已给出设计位置。

**开发版核对结果。** 从正式项目列表和项目工作区出发，原清单的 50 个源文件、57 组功能均可定位。实际显示的入口取决于项目角色、环境权限、后端能力及部署方式。下表的「原型」列记录早期设计演示的范围。

| 验证范围 | 已核对的结果 |
| --- | --- |
| 正式界面的浏览器交互 | 用隔离账号和 PostgreSQL 登录，创建项目，从项目名进入概览，生成内部项目密钥，刷新确认 v1，并查看真实发布空记录。 |
| 工作区导航回归 | 用可控接口数据验证 1 个组件、0 个环境和 0 个部署单元的首屏、旧入口搜索、窄屏导航、向导补目标后返回、固定计划确认页刷新、执行详情深链接及查看者权限。 |
| 后端与数据库 | 核对单目标执行与完整批次验收、审批授权和时效、资产脱敏、Windows 执行精确定位、密钥安全生成与重试、固定版本引用，以及数据库从 157 升到 158 后的备份恢复。 |

57 组是产品入口的覆盖数。本轮没有对每一种平台、部署模式和远端操作重新做全套现场演练。

本次核对范围是现有项目和发布界面，以及密钥自动生成这一指定改动。平台通用管理页面、仅在后端暴露的接口、规划中的三期能力和线上端到端验收分别由其对应范围跟踪。原型展示的样例结果均来自本地模拟。

## 此前容易遗漏的操作

本次浏览器核验打开了核对页链接的 24 个对应页面，并检查移动端筛选。制品页已验证示例 ZIP 下载、保留策略预览和在用版本保护。运行配置页已验证从确认元数据、审查参数，到固定两个示例版本、选择历史版本，以及不同环境间的隔离。其他组的演示范围按下面的逐项对照记录。

- 项目行的归档与恢复，来源启停与导入历史，构建取消、状态核实与日志，目标资产绑解绑。
- 制品引用保护、保留策略、文件头复检，多制品版本组合以及部署单元解除制品引用。
- AI 准备草稿、语言模板的导入与版本审查、任务成功条件、调度绑定和未决占用处理。
- 批次开放、暂停、继续、终止和验收；共享主机准备审批；Windows 安装登记、运行时包和回退计划。

## 逐项对照

### 我的项目

[原型中的对应页面](project-release-ux-prototype.html#projects) · [查看本页操作与条件](project-release-ux-prototype.html#coverage/projects)

| 核对项及源码 | 需承接的操作 | 已有交互或样例 |
|---|---|---|
| 项目目录与资料 · [ProjectsPage](../../src/pages/project-release/ProjectsPage.tsx) | 按名称、标识或说明搜索、使用中、已归档和全部筛选、翻页、刷新列表、查看项目资料、打开项目配置 | 查看项目及角色、进入项目概览 |
| 项目生命周期 · [ProjectsPage](../../src/pages/project-release/ProjectsPage.tsx) | 新建项目、编辑项目、归档项目、恢复项目 | 仅有设计说明 |

### 概览

[原型中的对应页面](project-release-ux-prototype.html#overview) · [查看本页操作与条件](project-release-ux-prototype.html#coverage/overview)

| 核对项及源码 | 需承接的操作 | 已有交互或样例 |
|---|---|---|
| 项目配置概览 · [ProjectConfigurationPage](../../src/pages/project-release/ProjectConfigurationPage.tsx) | 查看标识、角色和状态、刷新配置、读取失败重试、查看组件、环境、部署单元计数、进入可用模块 | 查看项目摘要与计数、从计数和栏目打开模块、刷新示例配置 |

### 组件

[原型中的对应页面](project-release-ux-prototype.html#components) · [查看本页操作与条件](project-release-ux-prototype.html#coverage/components)

| 核对项及源码 | 需承接的操作 | 已有交互或样例 |
|---|---|---|
| 组件管理 · [ProjectConfigurationPage](../../src/pages/project-release/ProjectConfigurationPage.tsx) | 查看组件、新建组件、编辑组件、删除组件 | 查看组件及关联配置、新建与编辑表单预览 |

### 项目来源

[原型中的对应页面](project-release-ux-prototype.html#sources) · [查看本页操作与条件](project-release-ux-prototype.html#coverage/sources)

| 核对项及源码 | 需承接的操作 | 已有交互或样例 |
|---|---|---|
| GitHub 与 Jenkins 固定来源 · [ProjectSourcesPanel](../../src/pages/project-release/ProjectSourcesPanel.tsx) | 查看和刷新来源、添加 GitHub Actions 来源、下载 GitHub 工作流模板、添加 Jenkins 来源、选择固定凭据版本、启用来源、停用来源 | 查看来源配置、添加 GitHub 来源表单预览、进入外部凭据 |
| 外部构建制品导入与历史 · [ProjectSourcesPanel](../../src/pages/project-release/ProjectSourcesPanel.tsx) | 导入已完成的 GitHub 构建、导入已完成的 Jenkins 构建、填写并校验 ZIP 摘要与平台、查看导入历史、复制导入摘要 | 导入构建表单预览 |

### 构建记录

[原型中的对应页面](project-release-ux-prototype.html#builds) · [查看本页操作与条件](project-release-ux-prototype.html#coverage/builds)

| 核对项及源码 | 需承接的操作 | 已有交互或样例 |
|---|---|---|
| 远端构建与核实 · [ProjectBuildsPanel](../../src/pages/project-release/ProjectBuildsPanel.tsx) | 按来源查看和刷新构建、手动触发、复制 GitHub 源码提交、核实状态、请求取消、查看日志及截断提示、从成功构建导入制品 | 查看示例构建结果、从记录打开制品 |

### 项目制品

[原型中的对应页面](project-release-ux-prototype.html#artifacts) · [查看本页操作与条件](project-release-ux-prototype.html#coverage/artifacts)

| 核对项及源码 | 需承接的操作 | 已有交互或样例 |
|---|---|---|
| ZIP 上传、下载和清理 · [ProjectArtifactsPanel](../../src/pages/project-release/ProjectArtifactsPanel.tsx) | 查看内容可用性、容量与引用、上传 ZIP、下载 ZIP、删除未引用制品、刷新列表、保存或关闭按组保留策略 | 上传表单预览、下载演示 ZIP、删除未引用的示例制品、阻止删除被引用版本、预览清理范围并应用示例策略 |
| 制品的平台检查与证据 · [ArtifactPlatformReport](../../src/pages/project-release/ArtifactPlatformReport.tsx) | 查看检查结果、重新检查制品、展开文件证据、汇总和首个冲突、查看截断与内容缺失提示 | 查看包信息和声明平台、打开模拟复检报告，查看样例 ZIP 的大小及 SHA-256 |

### 版本组合

[原型中的对应页面](project-release-ux-prototype.html#versions) · [查看本页操作与条件](project-release-ux-prototype.html#coverage/versions)

| 核对项及源码 | 需承接的操作 | 已有交互或样例 |
|---|---|---|
| 固定版本组合 · [ProjectVersionsPanel](../../src/pages/project-release/ProjectVersionsPanel.tsx) | 刷新组合、创建多制品组合、查看计划引用数、查看组合和条目 ID、摘要及文件报告、复制摘要、删除未被计划引用的组合 | 创建单制品组合表单预览、展开固定包条目、进入发布记录 |

### 环境

[原型中的对应页面](project-release-ux-prototype.html#environments) · [查看本页操作与条件](project-release-ux-prototype.html#coverage/environments)

| 核对项及源码 | 需承接的操作 | 已有交互或样例 |
|---|---|---|
| 环境目录 · [ProjectConfigurationPage](../../src/pages/project-release/ProjectConfigurationPage.tsx) | 查看环境、新建环境、编辑环境及分类、删除环境、进入环境权限和变量 | 查看环境及最近成功版本、新建和编辑表单预览、进入变量及权限 |

### 环境变量

[原型中的对应页面](project-release-ux-prototype.html#variables) · [查看本页操作与条件](project-release-ux-prototype.html#coverage/variables)

| 核对项及源码 | 需承接的操作 | 已有交互或样例 |
|---|---|---|
| 环境变量与版本化密钥引用 · [EnvironmentVariablesPanel](../../src/pages/project-release/EnvironmentVariablesPanel.tsx) | 查看和刷新变量、新增变量、编辑变量、移除变量、选择普通值或固定密钥版本 | 切换测试与生产环境、查看普通值和固定密钥引用 |

### 环境权限

[原型中的对应页面](project-release-ux-prototype.html#environment-access) · [查看本页操作与条件](project-release-ux-prototype.html#coverage/environment-access)

| 核对项及源码 | 需承接的操作 | 已有交互或样例 |
|---|---|---|
| 环境授权策略 · [EnvironmentAccessPanel](../../src/pages/project-release/EnvironmentAccessPanel.tsx) | 查看我的四类权限、查看审批要求及默认或独立策略、编辑授权成员、设置审批要求、保存或取消 | 按环境查看示例权限与审批条件 |

### 部署单元

[原型中的对应页面](project-release-ux-prototype.html#units) · [查看本页操作与条件](project-release-ux-prototype.html#coverage/units)

| 核对项及源码 | 需承接的操作 | 已有交互或样例 |
|---|---|---|
| 部署单元配置 · [ProjectConfigurationPage](../../src/pages/project-release/ProjectConfigurationPage.tsx) | 查看单元、新建单元、编辑单元、删除单元、进入目标资产、制品引用、运行配置和计划 | 查看部署关系、新建和编辑表单预览、进入四个关联入口 |

### 目标资产

[原型中的对应页面](project-release-ux-prototype.html#targets) · [查看本页操作与条件](project-release-ux-prototype.html#coverage/targets)

| 核对项及源码 | 需承接的操作 | 已有交互或样例 |
|---|---|---|
| 目标资产绑定与授权检查 · [ProjectTargetsPanel](../../src/pages/project-release/ProjectTargetsPanel.tsx) | 查看已关联资产、展开检查项、重新检查、搜索并分页选择候选、关联资产、解除关联 | 切换环境查看已关联资产与授权状态 |

### 制品引用

[原型中的对应页面](project-release-ux-prototype.html#artifact-reference) · [查看本页操作与条件](project-release-ux-prototype.html#coverage/artifact-reference)

| 核对项及源码 | 需承接的操作 | 已有交互或样例 |
|---|---|---|
| 部署单元固定制品 · [UnitArtifactPanel](../../src/pages/project-release/UnitArtifactPanel.tsx) | 查看当前引用、摘要和可用性、刷新引用、选择、更换、保存或取消、解除制品引用、查看文件头检查报告 | 按环境查看固定包、更换制品表单预览 |

### 运行配置

[原型中的对应页面](project-release-ux-prototype.html#runtime) · [查看本页操作与条件](project-release-ux-prototype.html#coverage/runtime)

| 核对项及源码 | 需承接的操作 | 已有交互或样例 |
|---|---|---|
| 运行参数与健康检查 · [UnitRuntimePanel](../../src/pages/project-release/UnitRuntimePanel.tsx) | 查看运行配置、刷新运行配置、首次配置与编辑、添加或移除有序参数、设置启动和停止超时、设置任务运行超时、配置本机健康检查、保存运行配置、清除运行配置、下载 IIS 反代站点配置包 | 查看运行配置 |
| 按部署模式填写专用配置 · [DeploymentConfigFields](../../src/pages/project-release/DeploymentConfigFields.tsx) | 设置发布目录与版本保留、设置 systemd 服务与数据持久化、配置 Windows 服务托管方式、配置服务账号及进程树上限、配置 IIS 站点与应用池、增删 IIS 站点绑定、设置 HTTPS 证书与 SNI、设置本机反代端口 | 仅有设计说明 |
| Linux Compose 运行配置 · [ComposeConfigFields](../../src/pages/project-release/ComposeConfigFields.tsx) | 增删容器服务、固定镜像摘要、配置运行身份及资源限额、配置自动重启、增删启动参数、增删端口映射 | 仅有设计说明 |
| AI 协助准备方案 · [ProjectAIDraftPanel](../../src/pages/project-release/ProjectAIDraftPanel.tsx) | 预览并确认单元上下文、生成发布与环境准备草稿、在个人对话查看草稿 | 预览并确认单元上下文、生成发布与环境准备草稿 |
| 语言模板预览与固定方案 · [RuntimeTemplatePanel](../../src/pages/project-release/RuntimeTemplatePanel.tsx) | 选择适用语言模板、查看准备要求、导入 AI 草稿参数、生成配置预览、返回修改、填入运行配置表单、确认并保存固定版本 | 查看准备要求、导入 AI 草稿参数、生成配置预览、返回修改、确认并保存固定版本 |
| 已审查方案版本 · [TemplateVersionPanel](../../src/pages/project-release/TemplateVersionPanel.tsx) | 选择已审查版本、查看配置及准备要求、复制固定摘要、应用到运行配置 | 选择已审查版本、查看配置及准备要求、应用到运行配置 |
| 任务成功条件 · [TaskResultFields](../../src/pages/project-release/TaskResultFields.tsx) | 启用结果契约、增删成功退出码、增删必需结果文件 | 仅有设计说明 |
| 任务调度策略与预览 · [TaskScheduleFields](../../src/pages/project-release/TaskScheduleFields.tsx) | 选择调度归属、配置 Cron 和 IANA 时区、选择漏跑策略、预览下次触发时间 | 仅有设计说明 |

### 发布计划

[原型中的对应页面](project-release-ux-prototype.html#plans) · [查看本页操作与条件](project-release-ux-prototype.html#coverage/plans)

| 核对项及源码 | 需承接的操作 | 已有交互或样例 |
|---|---|---|
| 任务目标绑定与运行占用 · [TaskBindingsPanel](../../src/pages/project-release/TaskBindingsPanel.tsx) | 选择目标及本人审批、下载专用登记凭据、查看登记和触发记录、运行一次、核实并解除占用、撤销登记凭据 | 仅有设计说明 |
| 固定发布计划与快照 · [UnitPlansPanel](../../src/pages/project-release/UnitPlansPanel.tsx) | 选择版本组合、创建并保存计划定义、取消创建、从已验证计划晋级、刷新计划列表、查看计划详情、查看固定快照、删除计划定义 | 选择版本组合、查看计划详情、查看固定快照 |
| Linux 文件、Compose 与 Windows IIS 发布 · [PlanFileRunPanel](../../src/pages/project-release/PlanFileRunPanel.tsx) | 选择固定资产和审批、创建并发布、开始排队运行、取消运行或停止等待、刷新运行、查看运行详情与事件、核实已完成结果、确认已激活文件或已部署容器/站点、核实当前容器或站点状态、预览并生成回退计划 | 仅有设计说明 |
| Linux systemd 发布与独立运行时准备 · [PlanServiceRunPanel](../../src/pages/project-release/PlanServiceRunPanel.tsx) | 选择目标与有效审批、创建并发布、准备独立运行时包、检查目标前置条件、开始排队运行、取消运行或停止等待、刷新运行、查看运行详情与执行步骤、核实已完成结果、预览并生成服务回退计划 | 选择目标与有效审批、创建并发布 |
| systemd 实际运行状态 · [ServiceRuntimePanel](../../src/pages/project-release/ServiceRuntimePanel.tsx) | 检查实际状态、刷新实际状态、查看健康与自启动一致性 | 仅有设计说明 |
| systemd 当前启动实例日志 · [ServiceLogPanel](../../src/pages/project-release/ServiceLogPanel.tsx) | 查看当前服务日志、手动刷新日志、开关每五秒自动刷新 | 仅有设计说明 |
| systemd 服务操作记录 · [ServiceOperationsPanel](../../src/pages/project-release/ServiceOperationsPanel.tsx) | 查看或刷新操作记录、启动服务、停止服务、重启服务、执行排队操作、取消操作、核对结果、结束中断操作 | 仅有设计说明 |
| Windows 服务发布及运行时包准备 · [PlanWindowsRunsPanel](../../src/pages/project-release/PlanWindowsRunsPanel.tsx) | 选择资产及有效审批、发布 Windows 服务、准备 Windows 运行时包、展开运行回执与步骤、请求停止、核实结果、查询实际服务状态、读取或刷新当前进程日志 | 仅有设计说明 |
| Windows 服务、IIS 站点与 Compose 容器运维 · [WindowsOperationsButton](../../src/pages/project-release/WindowsOperationsButton.tsx) | 查看实例操作历史、启动实例、停止实例、重启实例、核实当前状态 | 仅有设计说明 |
| 下载 Windows 安装定义 · [WindowsInstallerDownload](../../src/pages/project-release/WindowsInstallerDownload.tsx) | 选择安装目标资产、下载 Windows 安装定义 | 仅有设计说明 |
| 本机安装与人工向导结果登记 · [InstallerObservationsPanel](../../src/pages/project-release/InstallerObservationsPanel.tsx) | 导入本机 journal JSON、登记人工交接、登记版本复核或取消、登记重启后复核、刷新和查看安装登记 | 仅有设计说明 |
| 下载本地任务定义 · [LocalTaskDefinitionDownload](../../src/pages/project-release/LocalTaskDefinitionDownload.tsx) | 下载本地任务定义 | 仅有设计说明 |
| 任务结果归档与两路输出 · [TaskArchivesPanel](../../src/pages/project-release/TaskArchivesPanel.tsx) | 上传任务结果 ZIP、展开归档详情和文件摘要、查看标准输出与标准错误、下载结果包、删除结果归档 | 仅有设计说明 |

### 检查与审批

[原型中的对应页面](project-release-ux-prototype.html#checks) · [查看本页操作与条件](project-release-ux-prototype.html#coverage/checks)

| 核对项及源码 | 需承接的操作 | 已有交互或样例 |
|---|---|---|
| 发布审批 · [PlanReviewPanel](../../src/pages/project-release/PlanReviewPanel.tsx) | 申请审批、查看审批状态、批准申请、拒绝申请、撤销申请 | 申请审批、查看审批状态 |
| 控制面预检报告 · [PlanPreflightPanel](../../src/pages/project-release/PlanPreflightPanel.tsx) | 运行控制面预检、刷新报告、选择历史报告、展开检查明细、查看各目标检查与制品平台报告 | 运行控制面预检 |
| Linux SSH 只读预检 · [PlanSSHPreflight](../../src/pages/project-release/PlanSSHPreflight.tsx) | 选择 SSH 目标、检查 SSH 目标、查看只读预检结果 | 仅有设计说明 |
| Agent 主机只读探测 · [PlanProbePanel](../../src/pages/project-release/PlanProbePanel.tsx) | 选择目标资产、创建探测记录、开始探测、取消未发送探测、停止等待已发送探测、刷新探测、查看探测详情与平台证据 | 仅有设计说明 |
| 探测事件历史 · [ProbeEventTimeline](../../src/pages/project-release/ProbeEventTimeline.tsx) | 查看探测事件时间线、查看各次状态变化和原因 | 仅有设计说明 |
| 只读探测结果未知时解除占用 · [ProbeReconciliation](../../src/pages/project-release/ProbeReconciliation.tsx) | 填写现场核对说明、确认影响并重新验证身份、核对并解除占用 | 仅有设计说明 |
| 主机共享环境准备 · [HostPreparationsPanel](../../src/pages/project-release/HostPreparationsPanel.tsx) | 选择目标及本机授权来源、创建准备计划、批准准备计划、拒绝准备计划、取消准备计划、执行准备、只读重检 | 仅有设计说明 |
| Windows 服务计划兼容性 · [PlanWindowsCompatibilityPanel](../../src/pages/project-release/PlanWindowsCompatibilityPanel.tsx) | 选择 Windows 计划目标、检查计划兼容性、查看通过项与不匹配项 | 仅有设计说明 |

### 恢复与漂移

[原型中的对应页面](project-release-ux-prototype.html#recovery) · [查看本页操作与条件](project-release-ux-prototype.html#coverage/recovery)

| 核对项及源码 | 需承接的操作 | 已有交互或样例 |
|---|---|---|
| Windows 服务制品回退 · [WindowsRollbackButton](../../src/pages/project-release/WindowsRollbackButton.tsx) | 预览历史制品与修订、生成服务回退计划 | 仅有设计说明 |
| 期望制品与目标实际版本 · [PlanDriftPanel](../../src/pages/project-release/PlanDriftPanel.tsx) | 核对最新回执、查看目标制品摘要与修订、核验现场状态 | 仅有设计说明 |
| 中断自动续查与健康回退策略 · [PlanRecoveryPanel](../../src/pages/project-release/PlanRecoveryPanel.tsx) | 开启自动续查、关闭自动续查、查看续查次数及结果、查看当前回退策略 | 仅有设计说明 |

### 分批发布

[原型中的对应页面](project-release-ux-prototype.html#rollouts) · [查看本页操作与条件](project-release-ux-prototype.html#coverage/rollouts)

| 核对项及源码 | 需承接的操作 | 已有交互或样例 |
|---|---|---|
| 分批编排与先行依赖 · [ProjectRolloutsPanel](../../src/pages/project-release/ProjectRolloutsPanel.tsx) | 刷新与选择编排、新建分批编排、选择固定计划及先行依赖、调整批次大小、设置失败阈值与健康容量、选择摘流策略、保存编排 | 调整批次大小 |
| 逐批执行与验收 · [ProjectRolloutsPanel](../../src/pages/project-release/ProjectRolloutsPanel.tsx) | 查看目标回执与事件、从批次进入对应固定计划、确认健康容量及摘流、开放本批、执行待运行目标、确认接流并验收本批、暂停编排、恢复编排或失败目标、终止编排 | 仅有设计说明 |

### 定时晋级

[原型中的对应页面](project-release-ux-prototype.html#schedules) · [查看本页操作与条件](project-release-ux-prototype.html#coverage/schedules)

| 核对项及源码 | 需承接的操作 | 已有交互或样例 |
|---|---|---|
| 定时晋级预约 · [ProjectPlanSchedulesPanel](../../src/pages/project-release/ProjectPlanSchedulesPanel.tsx) | 新建预约、查看预约状态、刷新预约、取消预约、查看生成的草案 | 新建预约、查看预约状态、取消预约 |
| 晋级来源和目标配对 · [PromotionSourceFields](../../src/pages/project-release/PromotionSourceFields.tsx) | 选择生产单元、筛选匹配的测试或预发布计划、更换目标时重选来源 | 仅有设计说明 |

### 发布计划 Webhook

[原型中的对应页面](project-release-ux-prototype.html#webhooks) · [查看本页操作与条件](project-release-ux-prototype.html#coverage/webhooks)

| 核对项及源码 | 需承接的操作 | 已有交互或样例 |
|---|---|---|
| Webhook 规则与发送端 · [ProjectPlanWebhooksPanel](../../src/pages/project-release/ProjectPlanWebhooksPanel.tsx) | 新建规则、选择签名密钥固定版本、查看签名与投递要求、复制投递地址及请求体、刷新规则、禁用规则 | 新建规则、选择签名密钥固定版本、查看签名与投递要求 |

### 项目成员

[原型中的对应页面](project-release-ux-prototype.html#members) · [查看本页操作与条件](project-release-ux-prototype.html#coverage/members)

| 核对项及源码 | 需承接的操作 | 已有交互或样例 |
|---|---|---|
| 项目成员与角色 · [ProjectMembersPanel](../../src/pages/project-release/ProjectMembersPanel.tsx) | 查看成员及状态、刷新成员、添加成员、修改角色、移除成员 | 查看成员及状态、添加成员 |

### 项目密钥

[原型中的对应页面](project-release-ux-prototype.html#settings) · [查看本页操作与条件](project-release-ux-prototype.html#coverage/settings)

| 核对项及源码 | 需承接的操作 | 已有交互或样例 |
|---|---|---|
| 项目密钥与固定版本 · [ProjectSecretsPanel](../../src/pages/project-release/ProjectSecretsPanel.tsx) | 查看密钥版本、刷新密钥、创建密钥、轮换密钥、删除密钥 | 查看密钥版本、创建密钥、轮换密钥 |

### 服务客户端授权

[原型中的对应页面](project-release-ux-prototype.html#grants) · [查看本页操作与条件](project-release-ux-prototype.html#coverage/grants)

| 核对项及源码 | 需承接的操作 | 已有交互或样例 |
|---|---|---|
| 服务客户端授权 · [ProjectPlanServiceGrantsPanel](../../src/pages/project-release/ProjectPlanServiceGrantsPanel.tsx) | 新建客户端授权、刷新授权、查看授权详情、复制调用地址和固定标识、撤销授权 | 撤销授权 |

### 外部凭据

[原型中的对应页面](project-release-ux-prototype.html#external) · [查看本页操作与条件](project-release-ux-prototype.html#coverage/external)

| 核对项及源码 | 需承接的操作 | 已有交互或样例 |
|---|---|---|
| 外部凭据接入 · [ProjectSourcesPanel](../../src/pages/project-release/ProjectSourcesPanel.tsx) | 选择来源凭据及固定版本、查看外部连接 | 查看外部连接 |

