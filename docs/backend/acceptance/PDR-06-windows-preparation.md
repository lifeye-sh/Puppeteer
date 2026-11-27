# PDR-06 Windows 首次身份预留与制品准备

日期：2026-11-19。已增加内部 `projectscm.ReservedSID`、`projectwindowsjob.ReserveScope` 和 `Prepare`，将已有 ZIP 候选、服务 SID 只读副本和包装器配置串入有持久化意图的准备流程。schema 138、能力版本 124 不变；尚未开放 Windows Agent/API 发布能力。

## 首次服务身份

发布目录需要在服务首次启动前授予单元服务 SID 只读权限。`ReservedSID` 通过系统目录中的固定 `sc.exe showsid <受管服务名>` 获取名称对应的 SID，不创建服务，也不采信调用方提供的任意 SID。固定参数不经过 shell，5 秒超时、4 KiB 输出上限，不继承调用者环境或 PATH。`showsid` 属于微软记录的 [SC 命令](https://learn.microsoft.com/en-us/windows/win32/services/configuring-a-service-using-sc)。

`ReserveScope` 从本地预置的项目、单元、资产、Runner、根目录、包装器摘要及低权限账号生成 Scope。`Init` 和原生发布校验会再次核对名称对应的 SID。名称预留不证明服务已安装，也不证明其运行令牌正确；安装之后仍使用原来的 `ApplicationSID` 核实受管 SCM 定义及系统实际解析的身份。

原生测试在查询前后仅以 SCM_CONNECT / SERVICE_QUERY_CONFIG 确认固定夹具服务不存在，检查 SID 确定性、不同名称的区别、取消及非法名称拒绝。没有创建、启动、停止或删除宿主服务。

## 制品准备

本地先预置私有执行日志、绑定正确的发布单元及固定摘要的包装器。`Prepare` 的输入固定文件请求、包内程序、工作目录、参数、完整环境、进程数量和健康检查；不接收远端命令、外部运行时路径或任意下载 URL。

在占用准备记录之前，校验制品长度、SHA-256、ZIP 完整性/CRC/路径/数量/展开量，以及入口 EXE 和工作目录确实存在。应用配置共用 `projectwrapper.Program.Validate`，拒绝路径越界、重复环境变量、NUL 和超限参数。自包含 Node.js/Python 运行时可随包提供；系统运行时安装尚未接入。

准备和服务执行使用同一个 `execution.lock`。固定状态先写入 `windows-service-preparation.json`，再依次调用私有目录解包、应用只读发布副本和包装器配置生成。每个阶段先落盘意图，写入之后及动作完成后复查租约、取消和当前授权。

| 阶段 | 下一动作 |
|---|---|
| staging | 校验并写入私有候选 |
| publishing | 按固定服务 SID 生成只读副本 |
| configuring | 核实发布清单并生成固定摘要配置 |
| complete / ready | 返回供现有 Execute 使用的固定版本请求 |

准备日志仅保存原始请求摘要、绑定、时间和制品/配置回执，不存储程序参数或环境值正文。配置文件仍按应用的单元 SID 只读权限保存其实际运行参数和环境。

同一请求的完成重放会重新核实发布副本和配置，不再写文件。更改程序、环境、健康检查或请求绑定会冲突。准备结果未被对应服务执行的终态消费之前，不能直接覆盖为另一请求。准备未知或仍处于执行中时，重复准备及服务切换都被阻止；进程锁释放不代表允许重试。新增[准备取消与执行中断核实](PDR-06-windows-interruption-recovery.md)：原租约过期且未进入执行时可显式取消准备，随后仅允许新 ID、更高租约的请求；不自动删除或修补候选目录。

## 验证与范围

`python scripts/project-release/verify-windows-storage.py --profile preparation` 输出独立的 `.local/pdr/phase1-lab/windows-preparation-checks/verification.json`，不覆盖完整存储验收报告。该配置运行 Linux 回归、Windows amd64 测试构建、arm64 编译和静态检查，以及本机 SCM 只读、包装器和准备/切换测试。

测试覆盖正常准备—执行—下一版本、重复请求、输入替换、坏 ZIP、缺失入口、三个阶段失败、每个准备日志写入点失败、写入期间撤权、日志不含环境正文，以及真实 NTFS 重新打开和准备中强杀进程后的阻断。制品发布和 SCM 动作在准备状态机测试中使用模拟驱动；原生存储与身份测试不等同于 LocalSystem 权限下的完整安装部署验收。

测试启动只对尚未启动程序的 Windows 共享冲突（WinError 32）最多等待 10 秒；已启动的测试、访问拒绝、程序缺失和超时均不自动重试。完整存储验收中的 junction 拒绝及测试程序缺失仍保留为未解决项，不能用这份专项报告宣称全部通过。

本轮专项结果：2026-11-19 09:46:03–09:46:58 UTC，报告 `status=passed`；三个原生包均通过，无跳过测试。SCM 测试程序启动前发生两次共享冲突，等待后成功启动并通过。Windows arm64 为编译验证，宿主服务/IIS 写操作与 LocalSystem 完整发布生命周期未执行。

剩余：本地一体化安装入口、Agent 认证通道、控制面任务/审批/审计和页面、本地恢复接口的远端接入、开机策略、真实特权服务生命周期、日志与版本清理。IIS 和 Compose 仍沿用各自适配边界。
