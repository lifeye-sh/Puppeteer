# PDR-06 Windows 独立只读发布副本

日期：2026-11-19。内部存储与权限交接已实现并通过原生临时目录测试；SCM/IIS 的完整发布编排仍在开发。

`WindowsBinding` 单独记录项目、部署单元与一个服务 SID 或 IIS 应用池 SID，不复用 Linux UID/GID。生产发布入口要求 LocalSystem；拒绝 Everyone、Users、Administrators、LocalService/NetworkService 等共享账户作为应用读取身份。调用方必须从当前归属匹配的 OS 资源解析 SID，不能采用浏览器提交的任意 SID。

发布根仅授予 Authenticated Users 遍历权限。单元及版本目录由 SYSTEM/Administrators 控制，仅为绑定的应用 SID 增加读取与执行权限；应用无权写文件、删除、改 ACL 或修改所有者。所有目录句柄、ACL、链接数及重解析点均检查。副本从已固定清单的私有候选复制，源目录权限保持不变。正式版本通过不覆盖的目录重命名发布，重复尝试或不明归属目录均拒绝。

新增 `projectscm.ApplicationSID` 和 `projectiis.ApplicationSID` 只读查询。前者在 SCM 锁内核对完整服务定义；后者在虚拟账户查询前后核对站点/应用池定义。未安装、定义漂移和非 LocalSystem 调用均不会获准进行后续发布。真实特权身份查询仍需在服务测试环境验收。

验收：`python scripts/project-release/verify-windows-storage.py`。2026-11-19 最新报告通过 Linux 存储回归、Windows amd64 原生测试、Windows arm64 编译及静态检查。原生测试通过 Windows `AccessCheck` 和仅减少权限的受限令牌，核实读取/执行允许、写入/删除/修改 ACL 拒绝、其他应用 SID 读取拒绝。另覆盖版本副本篡改、额外/缺失文件、硬链接、绑定替换、重复发布以及原有版本保持可验证。未改变宿主 SCM/IIS 或启用任何令牌特权。

报告：`.local/pdr/phase1-lab/windows-storage-checks/verification.json`。当前用户临时目录测试不替代 LocalSystem 服务生命周期验收；报告保留符号链接特权和机器凭据写入的跳过项。

IIS 认证边界：拟议的匿名认证配置变更被自动审批审查拒绝，原因是一般发布授权不足以覆盖持久改变站点认证边界。该变更没有写入代码，现有认证配置保持原样。适配器已增加有效匿名身份及虚拟目录凭据的只读分类，不返回账户名或密码；`PoolReadsAnonymousContent` 仅判断匿名静态内容的应用池读取兼容性，不代替应用身份模拟或健康预检。后续编排不能静默增加共享身份权限。若确需改变认证方式，必须另行明确批准。

身份与访问检查的依据：[服务 SID](https://learn.microsoft.com/en-us/windows/win32/api/winsvc/ns-winsvc-service_sid_info)、[IIS 应用池身份](https://learn.microsoft.com/en-us/iis/manage/configuring-security/application-pool-identities)、[Windows 受限令牌](https://learn.microsoft.com/en-us/windows/win32/secauthz/restricted-tokens)。
