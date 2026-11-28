# PDR-06 Windows 应用进程树基础

日期：2026-11-19。`winjob` 为服务包装器的内部进程托管基础；尚未接通 SCM 包装器、配置文件校验、健康检查、持久日志或发布 API，不能据此标记控制台/Node/Python 服务发布已经完成。

实现要点：独立匿名 Job Object、`KILL_ON_JOB_CLOSE`、1–128 的进程数量限制、创建时通过 `PROC_THREAD_ATTRIBUTE_JOB_LIST` 原子关联。未启用后代脱离选项，不接受既有 PID，不采用先启动再加入 Job 的降级方式。环境变量完整显式传入，大小受限，拒绝大小写重复键与 NUL；进程窗口隐藏，不继承调用方句柄。LocalSystem 和提升的管理员身份被拒绝。可执行文件、运行时和工作目录的发布归属验证仍由上层包装器负责。

取消后终止 Job，等待活跃进程计数归零才报告清理完成；核实失败返回 `ErrCleanup`。主程序正常退出也清理残留后代。包装器被强制终止时，Windows 关闭其唯一 Job 句柄并清理整个进程树。

原生 Windows 测试通过：取消清理父/子进程、包装器强杀清理后代、主程序正常退出清理后代、进程上限阻止继续派生、重复停止结果一致、已取消请求不启动、环境变量重复和输入限制。测试只创建当前用户自己的测试程序进程和临时文件，未修改系统服务、身份或安全策略。

原始记录：`.local/pdr/phase1-lab/winjob-native.log`。amd64 原生执行、arm64 编译和静态检查通过。已加入 `scripts/project-release/verify-windows-storage.py` 的后续统一验证范围。

包装器读取基础已补充：`winprivate.RequireApplicationIdentity` 检查实际低权限服务令牌及其启用的部署单元 SID；`OpenApplicationFile` 核对 SYSTEM/Administrators 所有权、单元只读 ACL、非重解析单链接文件与最终路径。返回的只读句柄拒绝写入和删除共享，供上层在校验配置/程序摘要后保留到进程创建完成。原生测试确认普通用户不能伪装成服务身份，文件句柄持有期间无法覆盖或删除，错误单元 SID 被拒绝。记录：`.local/pdr/phase1-lab/winprivate-application-native.log`。完整包装器配置加载和 SCM 注册仍待接入。

平台条件为 Windows 10 / Windows Server 2016 或更新版本；原子 Job 关联不支持时直接失败，不能静默采用存在纳管窗口的方案。依据：[Microsoft 进程属性文档](https://learn.microsoft.com/en-us/windows/win32/api/processthreadsapi/nf-processthreadsapi-updateprocthreadattribute)。
