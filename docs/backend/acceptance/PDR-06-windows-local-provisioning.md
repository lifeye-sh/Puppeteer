# PDR-06 Windows 发布单元本地预置

日期：2026-11-24。增加独立本地命令和 `agent.ProvisionWindowsServiceUnits`，串联已配置单元的私有执行日志、发布身份绑定和固定摘要包装器预置。数据库 schema 138、公开能力版本 124 不变。

## 使用入口与前提

```powershell
nt-agent.exe --provision-windows-units --config C:\PDR\agent.json --wrapper-file C:\PDR\distribution\nt-app-runner.exe
```

该命令必须由 LocalSystem 运行；机器配置须通过 MachineStore 私有 ACL 检查。配置中的 `windowsServiceUnits` 已包含项目/单元/资产/Agent、预留服务 SID、发布根目录及可信包装器 SHA-256。私有根目录和发布根目录必须事先按各自 NTFS ACL 规则创建；命令不修复或放宽现有权限，也不创建这些基础目录。

配置和包装器路径只接受规范的本地盘符绝对路径，拒绝 UNC、设备路径、相对路径及目录穿越。包装器必须是大小受限的常规文件；内容按本地配置摘要与宿主 amd64/arm64 PE 架构校验。摘要不能来自应用上传内容的自我声明。

预置不能与注册、管理监督器、Linux 初始化、连接参数覆盖或健康回执选项混用。命令使用两分钟上下文，执行后退出；不连接控制面，不注册/启动服务，不自动打开 `allowServiceExecution`。Windows 常规服务运行/安装入口的原有门禁保持。

## 预置行为

1. 在写入前校验整批单元的配置、目录互斥、可信包装器摘要及 PE 格式/架构，避免后续单元的错误摘要导致前面单元先被修改。
2. 每个单元核对 LocalSystem、真实预留服务 SID 和两类根目录 ACL，再初始化严格绑定的私有执行日志。
3. 已有执行历史的单元不作为首次预置对象；取得执行锁后初始化发布单元绑定，再预置包装器。
4. 包装器固定为绑定单元下的 `nt-app-runner.exe`。缺失时独占创建；已存在时通过 ACL、单链接、绑定内容及完整字节校验确认一致。相同内容可重试，内容或绑定不一致一律拒绝，不覆盖已有文件。

操作不是跨单元事务。失败时保留已完成的预置证据，不自动删除目录或回滚 ACL。正常完成的单元可校验后重试；中断遗留的未完成发布绑定或不完整包装器会被原有校验阻断，不自动接管或“修复”。对已经进入服务执行的单元应使用独立的执行、查询和核实流程。

## 验证

```text
python scripts/project-release/verify-windows-storage.py --profile provisioning
```

独立报告：`.local/pdr/phase1-lab/windows-provision-checks/verification.json`。

2026-11-24 10:59:58–11:00:43（Asia/Shanghai）专项通过，复制后的产物摘要全部与构建清单一致。Linux Agent/包装器/命令行回归、Windows amd64 原生专项、arm64 编译及 Go vet 通过。三个原生组无跳过、无启动重试。

原生包装器测试验证真实 NTFS 上的独占预置、相同内容重试、不同内容和绑定拒绝、取消及拒绝后文件未改变；Agent 测试验证整批前置校验和错误传播；命令测试验证取消、本地路径规则及生产身份门禁。测试没有创建或启动宿主 SCM/IIS 服务，完整 LocalSystem 多单元预置流程尚未在特权环境实测，不能用这些结果认定 Windows 安装闭环或一期全部验收完成。

## 后续

仍需完成 Windows 服务安装/卸载、基础目录安全创建、配置轮换、生产持久化发布协调器及 API/UI，并完成真实特权 SCM/IIS 生命周期验收。本地预置命令不替代这些工作。
