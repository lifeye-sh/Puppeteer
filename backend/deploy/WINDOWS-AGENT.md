# Windows Agent 本地服务安装（预览）

更新：2026-11-24。Windows 11 专业版 x64 隔离试点已通过首次注册、SCM 安装、查询、启停和卸载。目标机使用固定 CA 与隔离注册服务完成心跳、设备密钥轮换和重连。

## 前提

- 在隔离 Windows 测试资产使用对应架构的本次构建 `nt-agent.exe`。amd64 已在 Windows 11 专业版上实测，arm64 当前只做编译验证。
- 使用提升权限的管理员 PowerShell。服务运行账户固定为 LocalSystem，不接受自定义账号、密码、额外启动参数或远程 SCM。
- 使用固定本地 NTFS 磁盘，目录必须为 `X:\NT-PDR-Agent`，其中盘符大写。根目录父级必须由受信任系统主体所有，普通用户不能删除子目录或改变其权限。现有目录 ACL 不合要求时拒绝安装，不自动修改权限。
- 默认使用 Windows 系统证书库验证后端 HTTPS。私有 PKI 可在 enroll 时传 `--windows-ca-file <机器私有 PEM 绝对路径>`，最多 12 KiB。此模式将专用 CA 固定在 Agent 机器配置中，注册与后续 TLS 连接只使用该信任池。当前暂不接收 mTLS 文件、代理初始配置、HTTP 开发模式或自更新配置。
- 控制中心创建有 CIDR/端口限制的一次性注册令牌；令牌不进入命令参数、日志或安装意图文件。

## 首次注册与安装

在可信程序所在目录运行，替换 HTTPS 地址和设备名称：

```powershell
$registration = Read-Host '一次性注册令牌' -AsSecureString
try {
    ([System.Management.Automation.PSCredential]::new('registration', $registration)).GetNetworkCredential().Password |
        & .\nt-agent.exe --windows-service enroll --service-root C:\NT-PDR-Agent --endpoint 'https://your-backend.example' --name windows-agent --token-file -
    if ($LASTEXITCODE -ne 0) { throw '注册未确认完成，先核实控制中心状态' }
} finally {
    if ($registration) { $registration.Dispose() }
}

.\nt-agent.exe --windows-service install --service-root C:\NT-PDR-Agent --config C:\NT-PDR-Agent\agent.json
if ($LASTEXITCODE -ne 0) { throw '安装未完成' }
C:\NT-PDR-Agent\nt-agent.exe --windows-service start --service-root C:\NT-PDR-Agent
if ($LASTEXITCODE -ne 0) { throw '启动未确认完成' }
C:\NT-PDR-Agent\nt-agent.exe --windows-service status --service-root C:\NT-PDR-Agent
```

`--token-file -` 从标准输入读取有界令牌；也可指定符合已有用户私有 ACL 规则的绝对令牌文件。注册成功后输出配置位置，不输出设备密钥。注册只保存配置，不安装或启动服务。

安装复制当前可信程序到固定目录，记录 PE 架构、SHA-256、Agent ID 与安装目录，使用 `NextTerminalAgent` 服务名和自动启动方式；安装后仍需显式执行 `start`。同内容的安装重试可补齐未完成文件并复用完全匹配的服务；不同二进制、不同配置或同名外部服务均拒绝覆盖。这不是覆盖升级入口。

SCM 的 `running` 表示服务进程正在运行。后端是否可达、设备是否已认证连接，要在 Agent 网关设备列表核实。配置没有发布单元时不会获得发布执行权限。

## 状态与故障处理

- 注册 HTTP 请求前持久化 `enrollment.json`；请求失败、超时、响应过大/非法或本地保存失败后保留该意图，不自动再注册。先在控制中心核实并撤销可能产生的设备及令牌，再由管理员检查未完成目录；不要盲目删除意图重试。
- `installation.json` 固定设备 ID 和程序摘要；合法设备密钥轮换不改变安装归属。配置、程序与清单均按私有 NTFS 规则读取，拒绝重解析点、硬链接与不符合要求的 ACL。
- 每次管理都核对程序命令行、服务类型、LocalSystem 账号、启动方式、依赖、SID 类型及设备描述归属；不一致时返回错误，不自动“修复”已有服务。
- 管理命令等待上限 45 秒；超时返回最后观察到的状态，不强杀进程、不自动重发动作。后续用 `status` 重新观察。
- `run` 仅允许真正的 LocalSystem SCM 服务进程从已安装路径进入；普通前台执行不会绕过检查。停止处理保留原有等待清理完成的语义，不提前报告停止。

## 停止和卸载

```powershell
C:\NT-PDR-Agent\nt-agent.exe --windows-service stop --service-root C:\NT-PDR-Agent
if ($LASTEXITCODE -ne 0) { throw '未确认停止，禁止继续卸载' }
C:\NT-PDR-Agent\nt-agent.exe --windows-service uninstall --service-root C:\NT-PDR-Agent
C:\NT-PDR-Agent\nt-agent.exe --windows-service status --service-root C:\NT-PDR-Agent
```

卸载只删除完全匹配且已停止的 SCM 服务，不自动停止活动服务。删除可能受其他 SCM 句柄影响，因此先返回 `delete_pending`；关闭其他服务管理句柄后再查询，实际不存在时返回 `absent`。保留本地配置、安装证据与部署数据，设备凭据需单独在控制中心撤销。

项目发布单元仍需配置并执行现有 `--provision-windows-units` 本地预置；此安装入口不创建项目发布目录、不授予应用服务账号权限、不修改 IIS。

在「项目发布 → 计划」选择匹配的 Windows 资产可发布、停止等待或核实服务运行。包装器单元本地预置时需要 `--wrapper-file`。原生 SCM 单元由本地配置固定包内 EXE 和系统工作目录，纯原生配置可省略该参数。两类配置、权限和恢复操作见 [Windows 服务发布运行](../../docs/backend/acceptance/PDR-06-windows-service-runs.md)。

验证范围与记录见 [Windows Agent 安装验收](../../docs/backend/acceptance/PDR-03-windows-agent-installation.md)。
