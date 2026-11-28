# PDR-01/05 Compose 配置与应用执行基础

日期：2026-11-19，分支 dev。此批是一期持续开发中的一项，不代表一期全部完成。

已补充：

- 配置 API、表单及计划快照支持 1–16 个 Compose 服务，镜像固定到完整 SHA-256，配置改变会改变计划摘要。
- 后端共享校验拒绝 root 身份、可变标签、非法镜像引用、重复名称、端口重叠、越界资源及其他模式混入 Compose 字段。未知字段继续由 API 严格解码拒绝。
- 内部适配器生成确定性配置，限定非 root、只读根目录、临时目录大小、CPU/内存/PID 和日志轮换；资源名称及标签绑定项目/单元。
- 新增初次部署、按旧定义更新、检查、停止及显式移除接口；拒绝接管其他资源，变更失败保留不确定语义。持久化运行、远端调用和应用健康由上层继续接入。
- systemd 配置提前拒绝 root 用户/组，与已有执行器保持一致。

运行 python scripts/project-release/verify-compose.py，已在真实 Docker Engine 验证生成配置解析、非 root HTTP 应用、字面参数、重复定义不重建、升级、进程退出码 9、回退及停止/重启。实际 Docker inspect 证据交给 Go 校验器复核，并注入身份、摘要、命令和权限变化验证拒绝逻辑。所有本次测试项目会显式清理，保留既有实验环境。

注意：没有容器健康检查时，Compose up --wait 可能在应用马上退出前返回成功；不能据此记录发布成功。本次验收另外读取实际退出码和 HTTP 响应。

宿主原生 Go 执行测试受测试文件锁定/消失影响，未宣称通过；向测试容器挂载宿主 Docker socket 的方案被自动审批拒绝，原因是会授予近乎完整的 daemon 控制权。替代方案仅由宿主固定脚本操作随机测试项目，构建/证据校验容器不接触 socket。直接 Go 客户端生命周期、持久化操作、数据卷、密钥注入及生产调度仍待完成。

配置 API 的 PostgreSQL 集成测试通过：Compose 保存/读取、版本更新、未知 privileged 字段拒绝、可变镜像拒绝；既有 systemd/Windows/IIS 配置、角色限制、快照及预检回归通过。前端 TypeScript 检查通过。

实现与验证边界见[包说明](../../../backend/internal/platform/projectcompose/README.md)。最近报告在 .local/pdr/phase1-lab/compose-checks/verification.json。
