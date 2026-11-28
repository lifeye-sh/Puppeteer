# PDR-03 Windows 机器凭据与服务身份

日期：2026-11-18。分支 dev；schema 126、能力版本 106、beta0.12 源码候选保持。未提交、发布或部署，未安装系统服务或提升本机权限。

## 交付

- 新增 `winprivate.MachineStore` 的目录创建、读取、独占创建和替换方法。身份来自实际进程令牌；仅允许 LocalSystem 或提升后的管理员，后者要求 Administrators 组启用、具有 owner 标记且非 deny-only。
- 管理员创建时所有者为 Administrators，SYSTEM 创建时所有者为 SYSTEM；两种机器描述符都只允许 SYSTEM/Administrators 的显式完整控制，不保留安装者的个人账号 ACE。
- ACL 校验收紧为精确主体集合，拒绝缺项、重复、继承、空/NULL DACL、其他主体、非完整控制及不匹配所有者。个人配置和机器配置不能相互接管；不修改既有权限来消除冲突。
- 复用已有相对句柄存储，避免祖先目录重命名将读写转向替代路径；保留 16 KiB、普通文件、单硬链接、本地固定磁盘及重解析点限制。
- Windows 服务工厂先检查 LocalSystem 身份，再读取机器配置；普通账号及提升管理员都不能作为服务运行身份。配置解析仍独立验证，服务入口尚未接入 SCM。
- SYSTEM 的默认配置写入策略与机器配置相同；为真实 SYSTEM 工厂和后续 SaveConfig 持久化编写专项测试。本机没有该身份，未将其计为通过。

旧的个人存储 API 仍保留。已有 API 创建的完整 ACL 不变；手工删除主体、加入重复 ACE 或混用个人/机器目录现在会被拒绝。这是明确的拒绝策略，没有迁移或自动修复操作。

## 实测与限制

当前进程经只读查询确认：不是 SYSTEM，也不是提升后的管理员。没有尝试启用特权、模拟用户或创建系统服务。

Windows amd64 原生执行通过：

- `TestMachineDescriptors`：使用 Windows 原生安全描述符构造、解析和验证；SYSTEM/Administrators 的两种所有者配置可被双方策略识别，个人描述符不能用作机器配置；拒绝缺少主体、重复、错误所有者、继承、宽松、只读、拒绝及空/NULL DACL。这是权限规则测试，不代表已使用两种真实令牌访问同一文件。
- `TestAdministratorOwnerEligibility`：启用且可作 owner 的 Administrators 组才满足条件；禁用、deny-only、缺少 owner、其他主体及空 SID 均拒绝。生产入口另检查实际进程的提升状态。
- `TestMachineIdentityRejection`：当前普通令牌调用全部机器存储入口均被拒绝，原个人文件内容和目录保持不变。
- `TestWindowsServiceIdentityGate`：非 SYSTEM 服务工厂在访问配置前拒绝，处理器返回初始化失败且不生成配置。
- 既有私有存储、目录联接点、父目录重命名防转向、Agent 轮换、传输验证、服务状态处理器及网络取消回归通过。服务解析/工作循环测试使用明确的个人测试存储，不冒充生产 LocalSystem 工厂测试。

本轮以下用例跳过，不能计入验收通过：

| 用例 | 原因 | 待补证据 |
|---|---|---|
| TestMachineFilesPrivileged | 无提升管理员/SYSTEM 令牌 | 真实机器 ACL 创建、读取、替换与个人写入拒绝 |
| TestWindowsServiceLocalSystemFactory | 无 SYSTEM 令牌 | 服务工厂读取机器配置、停止和 SaveConfig 保持机器 ACL |
| TestRejectReparsePoint | 缺少符号链接创建权限 | 文件/目录符号链接拒绝；联接点测试已实际通过 |

Linux 单元回归通过：

```sh
go test ./cmd/nt-agent ./internal/agent -count=1
```

Windows 验证命令（容器交叉编译后，在 Windows 执行测试二进制）：

```sh
GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go test -c -o winprivate.test.exe ./internal/platform/winprivate
GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go test -c -o cli.test.exe ./cmd/nt-agent
GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go test -c -o agent.test.exe ./internal/agent
GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go vet ./internal/platform/winprivate ./cmd/nt-agent ./internal/agent
```

```powershell
& ./winprivate.test.exe '-test.v' '-test.timeout=60s'
& ./cli.test.exe '-test.v' '-test.timeout=90s'
& ./agent.test.exe '-test.v' '-test.timeout=90s'
```

Windows amd64、arm64 编译通过；arm64 未原生运行。amd64 公开 CLI 门禁保持拒绝，不创建配置。版本一致性与差异格式检查通过；全局文档生成仍因既有 `Missing official default provenance: mail-enabled` 失败，另行核对更新文档的相对链接。临时编译产物已清理，未创建数据库或修改既有服务。

本轮只改变 Windows 内部存储与服务身份路径，没有 API、数据库和前端变化；不重复数据库或页面验收。

## 安装方案边界与下一步

首个候选运行身份固定为 LocalSystem，安装器必须在提升后的管理员上下文使用机器存储；不接收服务账号密码，不提供任意身份切换。该选择尚未成为发布支持矩阵，后续仍需验证权限范围并评估独立服务身份。

下一步在隔离 Windows 测试资产验证管理员创建 → SYSTEM 读取/轮换 → 管理员检查的真实链路，再完成二进制目录及祖先目录保护、SCM 注册权限、安装失败清理、停止/卸载、重启恢复和活动连接排空。机器凭据目录策略不等于可安全执行程序的目录策略，不能用本轮测试解除 Windows 公共启动门禁。

参考：[LocalSystem 令牌身份](https://learn.microsoft.com/en-us/windows/win32/services/localsystem-account)、[Windows 对象所有者规则](https://learn.microsoft.com/en-us/windows/win32/secauthz/owner-of-a-new-object)。实现使用本仓库当前 x/sys Windows 令牌和安全描述符接口；实际验证边界以上述测试记录为准。
