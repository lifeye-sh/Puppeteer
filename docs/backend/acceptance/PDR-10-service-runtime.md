# 服务实际运行状态

日期：2026-11-19；schema 136；能力版本 122。

服务详情提供显式“检查实际状态”，可选择每 10 秒刷新。展示当前运行/停止/失败状态、主进程 PID、systemd 自动重启次数、自启动设置和单次健康检查结果。发布历史保留原始结果；服务后来停止或异常不会把原有发布记录改写为失败。

`GET /api/projects/{id}/service-runs/{runId}/runtime` 仅允许查看当前实例对应的最新终态运行。新通道 `project-systemd.runtime.v1` 使用最多 15 秒的查询窗口，绑定当前 Agent 连接 epoch、目标作用域和原执行摘要。Agent 持有部署目录锁，核验制品、环境及服务定义，健康检查只访问配置的回环地址，单次最多 2 秒。前后服务 InvocationID、PID、状态和自启动设置必须稳定。

自启动设置与记录不符时返回漂移标记；定义或文件完整性不符、Agent 离线、并发发布、已恢复隔离或权限变化时不返回有效状态。此查询不重启服务、不改写发布结果、不自动修复漂移。读取前后复查当前项目环境运维和资产权限，审计成功后返回，响应不缓存。

验证：`verify-services.py` 在真实隔离 systemd 中通过 API + TLS Agent 查询活动服务，停止服务后确认 `inactive/not_running`，更改自启动后确认漂移标记；旧运行、隔离实例和审计失败均被阻断。协议回归检查有效回执及状态矛盾、请求 ID、执行 ID、连接 epoch 和截止时间篡改。

当前状态读取与启停操作分别记录。启停及恢复流程见[服务操作](PDR-10-service-operations.md)。

Windows 的 `GET /api/projects/{id}/windows-runs/{runId}/runtime` 在单元锁内核实当前 SCM 服务、PID、制品和健康状态。2026-11-24，试点资产 `work` 经真实 API 和 TLS Agent 执行停止、启动、重启后，独立读回 stopped、running、running。见[Windows 控制面与 SCM 验收](PDR-06-windows-service-runs.md)。
