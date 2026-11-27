# PDR-06 原生 Windows 服务适配器开发记录

日期：2026-11-19。本批新增 platform/projectscm 内部执行器，尚未完成完整 Windows 发布闭环。

已实现固定项目/单元命名、定义摘要、命令行参数转义、SCM 归属和配置漂移检查、安装、停止后替换、启停状态核对、依赖服务保护、跨进程命名互斥及失败不确定语义。执行身份要求进程实际为 LocalSystem；应用服务限 LocalService/NetworkService。部分创建失败保留服务和预期回执，不自动删除证据。

Windows 命名互斥锁按线程持有，代码在锁持有期间固定 OS 线程。服务恢复命令、重启动作和触发器均被拒绝，避免接管具有额外执行行为的现有配置。进程 PID、Win32 退出码和服务退出码来自实际 SCM 查询，不伪造完成结果。

已通过 Linux 定义/拒绝测试、Windows amd64/arm64 编译和 Windows 目标 go vet。初版 Windows amd64 原生测试通过参数往返、配置比较和非 LocalSystem 拒绝；加入百分号参数限制及 PID 检查后，最终原生测试文件遇到访问拒绝并消失，重跑未完成。最终改动的跨编译和便携测试通过。

原生测试未创建、修改、启动或停止宿主服务。LocalSystem 下真实 SCM 生命周期、应用目录 ACL、普通程序包装器、统一部署编排、Agent 接入仍待完成。Docker 模拟器不作为真实 SCM 验收。详见[适配器契约](../../../backend/internal/platform/projectscm/README.md)。
