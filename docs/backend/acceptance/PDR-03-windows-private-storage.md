# PDR-03 Windows 私有凭据存储基础

日期：2026-11-18。分支 dev；schema 126、能力版本 106、beta0.12 源码候选保持。未提交、发布或部署；未安装 Windows 系统服务。

## 交付范围

- 新增 Windows 专用 `internal/platform/winprivate`，创建当前进程账号的私有目录和文件，保护 DACL，不继承或自动修复现有权限。文件和直接父目录的所有者及显式 ACE 仅允许当前账号、SYSTEM、Administrators；拒绝空/NULL、宽松、继承或未支持的 ACL 组合。
- 配置路径要求本地固定磁盘绝对路径；拒绝 UNC、设备路径、备用数据流、保留名称、尾随点/空格及歧义路径。文件限 16 KiB，校验普通文件、单硬链接及重解析属性。
- 逐级通过已验证父目录句柄打开下一组件；最终读取、独占创建、替换和失败清理均基于句柄，不重新解析完整路径。真实测试发现仅持有目录句柄并限制共享不能可靠阻止目录重命名，已改为相对句柄访问，并加入重命名后放置替代目录的攻击场景回归。
- 注册写入使用独占创建；令牌、配置及初始传输配置读取按平台分流。轮换写入带私有 ACL 的同目录临时文件，刷新后以句柄重命名；失败按句柄删除临时文件，不截断已有配置。不声明断电恢复保证。
- `SaveConfig` 按平台持久化并限制大小；Linux 保留 0600 与文件/目录同步。`Rotate` 待切换密钥保存成功后才更新内存；采用配置中的 CA、客户端证书、代理和网关鉴权，保留重定向限制；释放客户端空闲连接。
- 远端失败保留待切换密钥；远端确认但本地提交失败时保留原内存状态，重启可从已有配置恢复并重试。

## 验证

Linux Go 1.27.3 容器内通过：

```sh
go test ./internal/agent ./cmd/nt-agent -count=1
go test ./internal/application -run 'TestR06MetricsAndKeyRotation|TestR06ManagedUpdateAndUnhealthyRollback|TestR06RegistrationConsumptionAndRevocation|TestProjectProbeAgent' -count=1
go vet ./internal/agent ./cmd/nt-agent
```

application 所选集成回归 148.715 秒通过，使用独立 PostgreSQL 测试容器，覆盖注册、真实设备轮换、Linux 监督更新/不健康回滚和 TLS 只读探测通道。未改变数据库或前端，本轮不重复迁移、备份恢复及页面验收。

Windows amd64 测试由容器交叉编译，在本机实际运行。可复现步骤（从 backend 编译到自有输出目录，再在 Windows 执行）：

```sh
GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go test -c -o winprivate.test.exe ./internal/platform/winprivate
GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go test -c -o agent.test.exe ./internal/agent
GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go test -c -o cli.test.exe ./cmd/nt-agent
GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go vet ./internal/platform/winprivate ./internal/agent ./cmd/nt-agent
```

```powershell
& .\winprivate.test.exe '-test.v' '-test.timeout=60s'
& .\agent.test.exe '-test.v' '-test.timeout=90s'
& .\cli.test.exe '-test.v' '-test.timeout=30s'
```

原生测试覆盖：

- 私有目录创建、中文和空格路径、独占创建、读取、替换、新建、活动读者导致替换失败、失败保留原文及清理临时文件。
- 宽松文件/目录 ACL、NULL DACL、未保护 DACL、硬链接、越界大小及非法路径拒绝。
- `TestRejectDirectoryJunction`：目录联接点祖先拒绝，原目标不被修改。
- `TestParentRenameCannotRedirectIO`：父目录检查后重命名并在原位置创建替代私有目录，读取、创建和替换始终作用于原目录，替代目录不变。
- 配置首次落盘失败不更新内存；HTTP 503 保留 pending；重启重试使用相同 pending；远端 204 后本地提交失败仍保留旧状态，恢复后成功提交。
- 自签 CA、网关 Basic 鉴权、自定义请求头与设备密钥共同生效；客户端证书轮换通过；不可信 TLS 仍拒绝。
- CLI 凭据助手拒绝仅有 POSIX 0600、但缺少私有 Windows ACL 的文件。

`TestRejectReparsePoint` 因本机缺少创建符号链接权限而跳过，未计为通过；目录联接点专项实际执行通过。尚未验证域账号、其他 Windows 版本、网络/可移动文件系统或断电恢复。

Windows amd64 与 arm64 的 Agent 编译通过；arm64 仅编译，未原生执行。amd64 CLI 启动门禁实际运行返回退出码 1，明确提示服务安装与生命周期未实现，且不生成配置。

版本一致性与 `git diff --check` 通过。全局文档生成检查仍因既有 `Missing official default provenance: mail-enabled` 失败；与本轮改动无关。临时测试数据库、网络与二进制输出在验收后清理，保留原有开发环境和缓存。

## 支持边界与后续

这里只完成当前进程账号的存储基础。以管理员账号创建的目录不等于已经满足 LocalSystem 或自定义服务账号的 ACL；后续安装器必须按实际运行身份设计和验收。Windows CLI 门禁继续保留，服务身份切换、二进制目录保护、SCM 安装/启停/卸载、证书私钥读取策略、Windows 磁盘路径和监督更新仍待完成。IIS、Windows 服务及普通应用的真实发布/回滚尚未开放。

接口依据：[NtCreateFile 相对目录句柄](https://learn.microsoft.com/en-us/windows-hardware/drivers/ddi/ntifs/nf-ntifs-ntcreatefile)、[FILE_RENAME_INFORMATION](https://learn.microsoft.com/en-us/windows-hardware/drivers/ddi/ntifs/ns-ntifs-_file_rename_information)、[GetSecurityInfo 句柄权限查询](https://learn.microsoft.com/en-us/windows/win32/api/aclapi/nf-aclapi-getsecurityinfo)。实现另对照本仓库使用的 Go 与 x/sys Windows 源码，并以本机原生结果验收。
