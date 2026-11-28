# PDR-03 Windows Agent 注册与安装

在 `dev` 分支实现 Windows Agent 本地注册和服务管理，2026-11-24 完成 Windows 11 专业版 x64 试点。本文记录安装器回归和试点实测两组结果。

## 实现范围

- `--windows-service enroll`：读取私有令牌文件或标准输入，HTTPS 注册 Windows 设备；请求前写入不含令牌的意图，异常后阻止自动重发，成功后以机器私有 ACL 保存配置。
- `install/status/start/stop/uninstall/run`：固定本地目录和服务名，机器目录与父级权限验证，PE 架构与摘要检查、设备归属清单、安装重试和部分文件恢复。
- 管理前及动作前核对 SCM 配置；外部同名服务、配置漂移、访问被拒绝均不被当成可覆盖的服务。启动和停止等待实际状态与 PID；超时不重发或强杀，运行中的服务禁止直接卸载。
- SCM 入口只接受已安装路径、LocalSystem 进程和真实服务上下文；继续使用已有启动/停止/取消状态机。LocalSystem 配置写入明确使用机器存储规则，失败不降级到用户 ACL。
- 设备管理页增加 Windows 预览操作说明；操作手册见 [WINDOWS-AGENT.md](../../../backend/deploy/WINDOWS-AGENT.md)。

## 验证

执行：`python scripts/project-release/verify-windows-storage.py --profile installation`。

最终结果：2026-11-24 11:37:19–11:37:54（Asia/Shanghai）专项通过。Windows 原生共 20 个顶层测试通过、1 个 LocalSystem 专项按身份条件跳过；Linux 回归和交叉编译/vet 通过，构建产物复制后的摘要一致。`npm run build` 通过，保留现有大分块体积提示；`git diff --check`、验证脚本语法与文档链接检查通过。

测试覆盖：

1. 原生 NTFS 文件预置、重复安装、部分安装恢复、程序摘要篡改、安装清单篡改、设备 ID 漂移、合法密钥轮换、无效输入和取消前不写入。
2. 模拟 SCM 首次安装、重复安装与启停去重、未知状态超时、PID 缺失、活动服务卸载拒绝、动作前配置漂移、权限错误不触发创建。
3. 真实 TLS 测试服务器与原生私有文件配合：注册成功、403、截断响应、身份/协议错误、响应超限、保存失败及后续不重发。
4. Windows 安装父目录 ACL 描述符规则，拒绝普通用户删除子目录、写 ACL、拥有父目录或通用写权限；区分只继承到子项的 ACE。
5. Linux Agent/connectivity/命令回归；Windows amd64 原生测试、arm64 编译、Go vet；前端 TypeScript/Vite 构建。

以上安装器回归的机器可读结果保存在 `.local/pdr/phase1-lab/windows-installation-checks/verification.json`，各原生步骤日志在同目录。

## Windows 11 专业版 x64 实机验收

2026-11-24，在授权的隔离资产 `work` 上，以 LocalSystem 运行 `windows-agent-check` V2。驱动使用实际发布的 Agent CLI、Windows SCM 和仅在环回监听的注册及 TLS 测试服务。全流程返回 `Passed: true`。

1. 生产 CLI 使用一次性令牌和专用 CA 注册，重复注册被拒绝。
2. 安装后通过 SCM 核实固定服务名、自动启动方式和 LocalSystem 账号。重复安装保留同一服务。运行中卸载被拒绝。
3. 启动服务后完成经固定 CA 验证的 TLS 连接、设备身份认证、心跳、密钥轮换和重连。
4. 使用 CLI 停止、再启动和查询运行中的服务，服务重新连接。最后停止、卸载并确认 SCM 返回服务不存在。
5. 驱动核对本次设备、机器私有 ACL 和程序摘要，逐文件归档，验证副本后释放固定安装目录。旧轮次按原设备 ID 和程序摘要独立收尾也通过。

V2 驱动 SHA-256 为 `69D9AC4A57DFB4F108A8E2E1035FBC6FB16ADAE8661329DF0E991C43729C5168`，Agent CLI SHA-256 为 `FA15DD9E048154CC323ECBD763B1DDC0331D1075168E6D5BCA11366BC5F639D5`。目标机曾在本轮专用机器私有目录中临时保留安装证据，已安排按归属清理。复核使用仓库内的 `windows-agent-check` 驱动、上述二进制摘要和本页脱敏运行记录。自动启动配置已核实，操作系统重启后的启动行为尚未实测。
