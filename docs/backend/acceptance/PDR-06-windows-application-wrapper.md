# PDR-06 Windows 控制台应用服务包装器

日期：2026-11-19。已实现 `backend/cmd/nt-app-runner` 与内部 `projectwrapper`，仍未接通发布 API、Agent 发布编排和真实特权 SCM 安装生命周期；不视为一期 Windows 发布整体完成。

包装器使用 `--service`、`--config`、`--config-sha256` 三个固定参数连接已经安装的 SCM 服务。只接受实际低权限服务身份及启用的单元 SID；自身不安装服务、不提升权限、不修改认证或 ACL。初始 SCM 定义使用手动启动，开机策略需由发布编排在健康确认后另行应用。

配置为带摘要的规范 JSON，固定项目/单元、服务 SID、已验证的发布回执、文件清单、包内 EXE、工作目录、参数、完整环境和进程数限制。可以指向包内自包含 Node/Python 运行时或 Go/控制台 EXE；系统外部运行时、环境安装和依赖准备尚未接入。配置不得含任意未知字段或重复键，拒绝摘要变化、越界路径、错误清单和大小写重复环境变量。

`PublishConfig` 仅由 LocalSystem 在确认发布副本和单元绑定后写入独占的 `unit-<id>/wrapper-<attempt>.json`，避免改变已有发布版本的完整性清单。配置不覆盖重写，不能通过同一尝试修补中断写入。配置可能包含应用环境值，错误日志只输出固定说明，不能将其正文写入控制面日志。

`PublishExecutable` 补充包装器的本地预置：只接受已初始化且绑定匹配的服务单元，以本地可信分发记录中的 SHA-256 校验程序，检查 amd64/arm64 PE64 控制台可执行格式，拒绝 DLL、错误架构和摘要变化。由 LocalSystem 将固定 `nt-app-runner.exe` 独占写入单元只读发布目录，不覆盖已有包装器、不操作 SCM。摘要不能采信应用上传方自行声明的可信值。原生测试使用测试 EXE 作为 PE 夹具，验证格式/摘要/架构、落盘内容、拒绝覆盖及生产身份门禁；不证明包装器已安装为实际服务。

启动时按配置再次核实实际服务身份、配置摘要、包内所有文件摘要、目录与文件的 SYSTEM/Administrators 所有权及单元只读 ACL。文件和目录句柄保留到应用退出，拒绝写入/删除共享。子程序由 Job Object 原子托管；SCM 停止/关机、控制通道丢失和启动超时均取消并停止自有进程树，清理不确定时返回服务错误。

SCM `Running` 只表示受管程序已经通过短暂的存活检查，不能当作 HTTP/TCP 健康成功。正式发布仍需上层健康检查、回滚日志、启动策略和运行结果持久化。当前进程退出采用 Job 终止，应用级优雅退出及持久 stdout/stderr 日志尚未接入。

上层已有内部[版本切换与持久化日志](PDR-06-windows-service-switch.md)，覆盖已准备版本的健康检查、失败回退和未知状态阻断；该内部实现尚未接通生产发布链路。

已验证：Linux 下配置合同及相关模块回归；Windows amd64 原生配置/状态机测试；Windows amd64 包装器构建、arm64 编译和静态检查；发布文件和目录句柄原生保护测试。状态机测试使用模拟 SCM 控制通道，覆盖正常停止、关机、控制通道丢失、异常退出、清理失败、启动失败、提前停止及启动超时；不冒充真实 SCM 服务生命周期验收。

记录：`.local/pdr/phase1-lab/projectwrapper-native.log`、`.local/pdr/phase1-lab/winprivate-application-native.log`。构建输出：`.local/pdr/phase1-lab/nt-app-runner.exe`。
