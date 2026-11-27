# PDR-03 Windows 服务状态处理器

日期：2026-11-18。分支 dev；schema 126 / 能力版本 106 / beta0.12 源码候选保持。未提交、发布或部署，未在本机安装系统服务。

## 本轮交付

- 从命令行入口抽出共享 `runAgent` 循环，保留重连退避、设备密钥轮换、健康确认及 Linux 更新交接行为。
- 新增 Windows 专用 `svc.Handler` 实现，以及读取私有配置并构造真实 Agent 工作循环的工厂。入口仍被门禁关闭，没有调用 `svc.Run` 或写入 SCM。
- 初始化成功后才报告 Running；该状态只代表本地准备完成，和 Agent 在线、资产绑定或部署就绪分别判断。
- 支持 Stop、Shutdown、Interrogate。忽略外部请求伪造的 CurrentStatus；暂停/继续等未支持命令不能改变状态或获得额外能力。
- 停止取消同一 context，并等待初始化或工作循环实际返回。重复停止不重置超时；初始化/停止默认预算各为 30 秒。超时保留 StopPending，不提前返回、不伪造 Stopped、不用定时 checkpoint 掩盖挂起；清理完成后以失败码退出。
- 初始化失败、工作循环意外返回（包括没有错误却自行退出）、清理失败和控制通道关闭均返回固定错误码，不将原始错误内容写入 SCM 状态。终态由 svc 框架在 Execute 返回后报告。
- 服务配置要求私有 Windows ACL、规范 UUID、64 字符十六进制设备密钥及合法 pending key；拒绝未知 JSON 字段、尾随内容和不支持的配置。当前拒绝开发 HTTP、Linux 更新配置、磁盘采集路径、外部 CA/客户端证书文件；后续服务身份和文件读取策略验收后再扩展。服务启动参数不能更改工厂固定的配置路径。

服务错误码：

| 代码 | 含义 |
|---|---|
| 1 | 处理器未配置 |
| 2 | 初始化失败 |
| 3 | 工作循环异常退出或停止清理失败 |
| 4 | 初始化超时 |
| 5 | 停止超时 |
| 6 | 控制请求通道异常关闭 |

0 表示处理器接受停止、等待回收后正常返回；不表示真实 SCM 场景已验收。超时后如果初始化/工作循环一直不返回，处理器会继续等待；没有强杀子进程或强制解锁能力。

## 验证证据

Linux Go 1.27.3 容器测试通过：

```sh
go test ./cmd/nt-agent ./internal/agent -count=1
go test ./internal/application -run 'TestR06ManagedUpdateAndUnhealthyRollback|TestR06MetricsAndKeyRotation|TestProjectProbeAgent' -count=1
go vet ./cmd/nt-agent
```

独立 PostgreSQL 集成回归 146.880 秒通过，覆盖 Linux 真实监督子进程更新、不健康版本回滚、设备密钥轮换与 TLS 只读探测通道。公共运行循环的 HTTP 503 和握手等待取消测试通过；本轮未改变 API、前端或数据库，不重复页面和迁移验收。

Windows amd64 交叉编译后在本机原生执行：

```sh
GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go test -c -o cli.test.exe ./cmd/nt-agent
GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go vet ./cmd/nt-agent
GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build -o nt-agent.exe ./cmd/nt-agent
GOOS=windows GOARCH=arm64 CGO_ENABLED=0 go build -o nt-agent-arm64.exe ./cmd/nt-agent
```

```powershell
& .\cli.test.exe '-test.v' '-test.timeout=90s'
```

原生测试通过：

- `TestWindowsServiceStopLifecycle`：正常启动、停止、关机、查询、无效暂停/继续、伪造 CurrentStatus、重复停止及等待清理完成。
- `TestWindowsServiceFailures`：初始化失败、无工作循环、工作循环错误及意外正常返回。
- `TestWindowsServiceStartTimeoutAndEarlyStop`：初始化期间取消、超时后等待初始化回收。
- `TestWindowsServiceStopTimeoutAndLostControls`：停止超时不冒充终止，不假报进展；控制通道关闭不忙循环。
- `TestWindowsServiceConfiguration`：私有 ACL、设备/探测标识和密钥校验、未支持配置、畸形/未知字段/尾随 JSON 拒绝。
- `TestWindowsServiceStopsRealWorker`：使用隔离开发 HTTP 注入真实 Agent 循环，停止命令触发取消并等待返回。该测试注入绕过了配置工厂的 HTTPS 要求，没有改变生产校验。
- `TestWindowsServiceConfiguredWorker`：实际私有配置工厂生成工作循环，离线状态下可正常停止；没有声称控制面已连接。
- `TestWindowsServiceCleanupFailure`：停止后工作循环报告错误，退出码保留失败。
- `TestWorkerCancellation` 与既有 `TestWindowsCredentialIO`：网络等待取消与私有凭据读写回归。

本轮状态处理器测试没有跳过。arm64 仅编译，未原生运行。amd64 CLI 门禁实际执行返回退出码 1，提示 Windows 安装与 SCM 验收未完成，且未生成配置。

版本检查、Go vet 和差异格式检查通过。全局文档生成检查仍受既有 `Missing official default provenance: mail-enabled` 阻断；本轮另检查更新文档的相对链接。临时数据库、网络与二进制输出在验收后清理，保留既有环境和缓存。

## 尚未交付

这次验收使用原生 Go channel 驱动 `svc.Handler`，没有经由真实 SCM 注册或执行服务。服务身份 ACL、二进制目录保护、SCM 安装/启停/卸载、故障恢复策略、活动 SSH/探测会话完整排空、系统关机、主机重启以及证书文件读取仍待验收。Windows 公共启动入口和部署写操作继续关闭。

后续先完成安装身份与目录权限方案、安装/卸载接口及隔离服务资产测试，再接入公开服务入口；不能仅因本处理器测试通过而解除 Windows 门禁。

接口依据：[微软服务状态转换](https://learn.microsoft.com/en-us/windows/win32/services/service-status-transitions)、[SERVICE_STATUS 字段](https://learn.microsoft.com/en-us/windows/win32/api/winsvc/ns-winsvc-service_status)、[ServiceMain 初始化与清理](https://learn.microsoft.com/en-us/windows/win32/services/service-servicemain-function)，另核对当前依赖 x/sys/windows/svc 的 Handler 契约。
