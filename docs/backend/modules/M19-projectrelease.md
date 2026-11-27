# M19 项目与发布

管理个人及协作应用项目，逐步接入跨平台制品、计划与发布。

状态：全量设计任务说明，模块未整体完成；阶段实现以[逐轮验收记录](../migration-rounds.md)为准。业务分组：应用交付。首次交付批次：PDR。目录：`backend/internal/modules/projectrelease`。

## 开发范围

- 项目创建、编辑、归档与恢复
- 所有者及显式成员访问、版本检查与事务审计
- 组件、环境与部署单元定义
- 跨平台配置兼容校验与同项目引用保护
- 目标资产关联、实时授权复查和基础检查报告
- 所有者、维护者、查看者角色与成员管理
- 环境变量、项目密钥加密版本和固定引用
- 启动程序、参数、工作目录、超时与健康检查定义
- ZIP 制品版本、摘要校验、配额、下载及备份恢复
- 部署单元固定制品引用、平台声明匹配与在用删除保护
- PE/ELF 文件头证据、冲突阻断及旧制品重新检查
- 不可变多组件多平台版本组合、稳定摘要与制品引用保护
- 单部署单元计划快照、配置变化提示、固定资产与密钥版本保护
- 控制面预检、制品与密钥复验、限量报告历史及按读者权限脱敏
- 单资产只读探测运行 API/页面、分页历史、权限脱敏、幂等、冲突占用、未知结果人工核对与占用解除、有界状态事件历史及一致性检查、事务审计与恢复隔离；另提供环境动作策略、独立审批、Linux 私有目录文件发布、固定构建导入及 Jenkins 手动构建、关联核对、日志与取消
- 跨平台运行配置模板预览、显式保存和环境准备要求
- 用户确认元数据的 AI 发布草稿、上下文脱敏及执行工具禁用

## 本模块不负责

- 平台自身部署
- 尚不提供完整跨平台部署、所有权转移或来源自动构建

## 交付切片

- 首次交付：项目、成员、组件、环境、部署单元、目标资产、变量/密钥、启动参数与健康检查定义、ZIP 制品管理、单元固定引用、PE/ELF 头检查、不可变版本组合、单元计划快照、控制面预检报告与内部探测运行持久化，版本检查和事务审计。
- 后续交付：按 PDR 计划接入服务/IIS 专用配置、环境级授权、完整预检、完整 ABI/运行时校验、审批、执行编排与跨平台执行。
- 完整范围以本卡功能清单为准，首次批次不代表所有扩展功能已经完成。

## 数据所有权

- `release_projects`
- `release_components`
- `release_environments`
- `release_units`
- `release_unit_targets`
- `release_project_members`
- `release_project_secrets`
- `release_project_secret_versions`
- `release_environment_variables`
- `release_artifacts`
- `release_artifact_chunks`
- `release_versions`
- `release_version_items`
- `release_plans`
- `release_plan_targets`
- `release_plan_secret_refs`
- `release_preflight_reports`
- `release_probe_runs`
- `release_probe_steps`
- `release_probe_events`
- `release_plan_reviews`
- `release_file_instances`
- `release_file_runs`
- `release_file_events`
- `release_sources`
- `release_source_imports`
- `release_build_runs`
- `release_service_instances`
- `release_service_runs`
- `release_service_events`
- `release_asset_reservations`
- `release_service_operations`
- `release_windows_runs`
- `release_windows_operations`
- `release_file_operations`
- `release_host_preparations`
- `release_template_versions`
- `release_service_operation_events`

仅本模块的 Repository 可以更改这些表。跨模块操作通过公开用例接口；共享事务由 application/workflows 编排，不直接传出数据库连接。

## 对外契约

- Projects.List
- Projects.Get
- Projects.Create
- Projects.Update
- Projects.SetArchived
- Projects.Configuration
- Projects.SaveComponent
- Projects.SaveEnvironment
- Projects.SaveUnit
- Projects.DeleteConfiguration
- Projects.TargetState
- Projects.BindTarget
- Projects.UnbindTarget
- Projects.Members
- Projects.ChangeMember
- Projects.Secrets
- Projects.SaveSecret
- Projects.DeleteSecret
- Projects.Variables
- Projects.SaveVariables
- Projects.Runtime
- Projects.SaveRuntime
- Projects.Artifacts
- Projects.CreateArtifact
- Projects.ArtifactData
- Projects.DeleteArtifact
- Projects.UnitArtifact
- Projects.SaveUnitArtifact
- Projects.InspectStoredArtifact
- Projects.ReleaseVersions
- Projects.ReleaseVersion
- Projects.CreateReleaseVersion
- Projects.DeleteReleaseVersion
- Projects.ReleasePlans
- Projects.ReleasePlan
- Projects.CreateReleasePlan
- Projects.DeleteReleasePlan
- Projects.PreflightReports
- Projects.RunPreflight
- ProbeRuns.Enqueue
- ProbeRuns.Get
- ProbeRuns.History
- ProbeRuns.Inspect
- ProbeRuns.ReconcileTx
- ProbeRuns.Begin
- ProbeRuns.Complete
- ProbeRuns.Cancel
- ProbeRuns.Expire
- ProbeRuns.ExpiredProbeRuns
- ProbeRuns.ExpireAvailable
- ProbeRuns.Interrupt
- ProbeRuns.QuarantineRestore
- FileRuns.Create
- FileRuns.Begin
- FileRuns.Complete
- FileRuns.ConfirmResult
- FileRuns.ExpirePage
- Projects.Sources
- Projects.CreateSource
- Projects.EnableSource
- Projects.CommitImport
- Projects.SourceImports
- Projects.BeginBuild
- Projects.CommitBuildObservation
- Projects.RequestBuildCancel
- Projects.QuarantineBuilds
- Projects.FileRollbackPreview
- Projects.PrepareFileRollback
- Projects.RuntimeTemplates
- Projects.PreviewRuntimeTemplate
- Projects.AdvisoryContext
- ServiceRuns.Create
- ServiceRuns.Begin
- ServiceRuns.Complete
- ServiceRuns.ExpirePage
- ServiceRuns.QuarantineRestore
- ServiceRuns.ConfirmResult
- Projects.PrepareServiceRollback
- ServiceRuns.LogsRequest
- ServiceRuns.AuthorizeLogsResult
- ServiceRuns.PreviewDispatch
- ServiceRuns.CheckPreflight
- ServiceRun.AuthorizeRuntimeResult (latest owned instance; current operate and asset permissions; audit before response)
- Projects.ServiceOperations
- Projects.CreateServiceOperation
- Projects.StartServiceOperation
- Projects.CancelServiceOperation
- Projects.ReconcileServiceOperation

这些是待实现的端口草案，不是已完成的 Go API。请求类型、错误、幂等键和授权前置条件必须在编码前补齐。

## 事件

- project.created
- project.updated
- project.archived
- project.restored
- project.components.created
- project.components.updated
- project.components.deleted
- project.environments.created
- project.environments.updated
- project.environments.deleted
- project.units.created
- project.units.updated
- project.units.deleted
- project.targets.bound
- project.targets.unbound
- project.members.added
- project.members.updated
- project.members.removed
- project.variables.updated
- project.secrets.created
- project.secrets.rotated
- project.secrets.deleted
- project.runtime.updated
- project.runtime.cleared
- project.artifacts.uploaded
- project.artifacts.downloaded
- project.artifacts.deleted
- project.unit-artifact.selected
- project.unit-artifact.cleared
- project.artifacts.inspected
- project.versions.created
- project.versions.deleted
- project.plans.created
- project.plans.deleted
- project.plans.preflighted
- project.probes.queued
- project.probes.dispatched
- project.probes.completed
- project.probes.cancelled
- project.probes.unknown
- project.probes.reconciled
- project.files.queued
- project.files.dispatched
- project.files.succeeded
- project.files.unknown
- project.files.reconciled
- project.sources.created
- project.sources.updated
- project.sources.imported
- project.builds.submitted
- project.builds.dispatch_recorded
- project.builds.observed
- project.builds.cancel_requested
- project.builds.log_viewed
- project.files.rollback_prepared
- project.files.activation_confirmed
- project.services.queued
- project.services.dispatched
- project.services.succeeded
- project.services.failed
- project.services.unknown
- project.services.cancelled
- project.services.expired
- project.services.reconciled
- project.services.rollback_prepared
- project.services.logs_viewed
- project.services.preflighted
- project.release.succeeded / failed / unknown / cancelled (M14 outbox; opaque run ID and state only)
- project.services.runtime_viewed

事件 payload 仅包含必要 ID、revision、状态与脱敏信息。消费者不得把事件中的旧授权作为当前授权。

## 开发前置与集成

- [F00 公共基础设施](F00-platform.md)
- [M01 身份与组织](M01-identity.md)
- [M02 权限与访问策略](M02-authorization.md)
- [M08 审计与录像](M08-audit.md)

前置表示开发顺序；运行时通过端口和应用层注入协作模块，不表示可绕过身份/权限检查。身份与权限同批次集成验收。涉及的跨模块流程见[模块开发规划](../module-development-plan.md)。

## 前端契约证据

- [src/api/project-release-api.ts](../../../src/api/project-release-api.ts)

同一个前端 API 文件可能聚合多个模块，不据文件名称判断所有权；每条路由的所有者在 OpenAPI operationId 与模块注册表中固定。

## 使用文档补充需求

来源与版本差异见[文档核对说明](../usage-docs-review.md)。下列仍是待开发要求。

本模块提供跨需求共用的基础机制，不拥有使用场景规则。

协作项：无独立登记项。

## 已确定的实施规范

先读[实施决策与开发门槛](../implementation-decisions.md)。本模块参与的接口、状态机、依赖和实机验收：

- [../CROSS-PLATFORM-PROJECT-RELEASE-CENTER-IMPLEMENTATION-PLAN.md](../../CROSS-PLATFORM-PROJECT-RELEASE-CENTER-IMPLEMENTATION-PLAN.md)

## 验收条件

- 未授权的跨用户访问拒绝
- 并发修改只有一个成功
- 归档后禁止编辑但保留成员撤权
- 审计不复制项目正文
- 跨项目引用和不兼容定义被拒绝
- 引用中禁止删除
- 审计失败整体回滚
- 成员角色与资产权限取交集
- 撤权与配置写入顺序一致

同时满足[统一交付标准](../module-development-plan.md#统一交付标准)。

---

由 `node scripts/backend-module-docs.mjs` 根据 `module-catalog.json` 、usage-requirements.json、usage-docs-sources.json 和脚本中的交付切片生成。修改功能、表归属、端口和验收项应先修改目录 JSON，再重新生成。
