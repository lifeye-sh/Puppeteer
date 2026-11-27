# PDR-06 Windows 候选版本与选择日志

日期：2026-11-19。当前范围为 Windows NTFS 文件存储及内部版本状态机，尚不代表 Windows 服务/IIS 的完整发布链路可用。

已实现 Windows `projectfiles.Stage/Verify` 和版本初始化、选择、回滚、当前版本读取、未决切换核实。生产入口要求实际 LocalSystem 身份；私有目录只允许 SYSTEM、Administrators，应用程序尚无权读取候选文件。版本选择只是文件版本选择结果，不表示应用已经启动或健康。

文件操作通过已校验目录句柄逐段定位，拒绝重解析点、硬链接、宽松 ACL、设备名及替代数据流。先完整校验 ZIP 摘要、条目、CRC 和展开限制，再创建独占候选目录；中途写入失败留下隔离的 pending 目录，禁止用同一尝试覆盖。清单固定摘要，核对完整树成员、每个文件大小和摘要，拒绝额外或缺失文件。

版本日志使用同目录完整临时文件、非替换首次发布、原子替换及文件/目录刷新。切换先保存意图；未决意图阻止重试。核实只记录已发生的状态，旧状态仍有效时记为 `not_applied`，不会重新执行切换。私有空锁文件的写入和删除共享限制实现跨进程串行；强制终止后由操作系统释放句柄。

验收命令：

```powershell
python scripts/project-release/verify-windows-storage.py
```

本次验收通过：Linux 候选/选择回归、Windows amd64 原生存储、Windows arm64 编译和静态检查。Windows 原生测试在当前用户的独立私有临时目录执行，覆盖实际 NTFS ACL、目录联接拒绝、父目录更名不改变已固定目标、文件篡改、重复请求、版本回滚、旧读句柄保持旧版本，以及三个切换检查点的进程强杀和核实。生产入口拒绝非 LocalSystem 的检查同时执行。

报告及完整日志位于 `.local/pdr/phase1-lab/windows-storage-checks/verification.json` 及同目录日志。报告明确保留两个跳过项：需要符号链接创建特权的测试和需要管理员/LocalSystem 的机器凭据写入测试。目录联接测试实际通过；跳过项不计作通过。

后续仍需：独立可读发布副本与服务 SID ACL、应用可写数据目录、SCM/IIS/包装器完整编排和 TLS Agent/API/页面接入、特权原生资产验收。私有 pending 清理需要纳入有归属记录的保留策略，不允许直接删除不明目录。
