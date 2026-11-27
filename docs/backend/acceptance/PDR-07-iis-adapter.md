# PDR-07 IIS 执行器开发记录

以下为 2026-11-19 的适配器开发记录。2026-11-24 的 Agent、HTTP API、权限、运维、IIS 托管和原生发布验收见 [Windows 11 试点记录](PDR-07-iis-windows11-pilot.md)。

当日范围。本批新增内部 IIS 定义、执行器及固定 PowerShell/Microsoft.Web.Administration 脚本，尚未接入生产发布。

实现独立站点/应用池命名、旧定义核对、停止后替换、根应用/虚拟目录约束、专用应用池身份、跨站点绑定冲突检查、配置提交及启停结果核对。调用要求实际 LocalSystem 身份，跨进程写操作使用机器级互斥；输入经结构化校验和 JSON stdin 传递，不拼接用户脚本。

同时补充控制面 IIS 绑定重叠拦截，覆盖通配 IP/主机名与非 SNI HTTPS 重叠。证书模型包含现有证书指纹及 SNI；由于非 IIS 应用也可能占用 HTTP.sys SSL 注册，HTTPS 写操作暂时明确拒绝，待补齐系统级注册归属核验后再开放。

便携定义、路径、跨项目及绑定冲突测试通过；固定脚本 PowerShell 语法解析通过；Windows amd64/arm64 编译及 Windows 目标 go vet 通过。本机没有进行 IIS 写操作，Docker 模拟不代表真实 IIS 内核/服务验证。站点真实生命周期、目录 ACL、HTTP.sys、ASP.NET 运行时和 Agent 编排仍待实现或验收。

契约见[包说明](../../../backend/internal/platform/projectiis/README.md)。
