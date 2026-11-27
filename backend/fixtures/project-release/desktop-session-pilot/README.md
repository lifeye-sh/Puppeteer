# Windows 桌面会话验收夹具

这个 x64 WinForms 安装向导仅向当前用户安装一个可关闭的示例窗口。安装向导和安装后的程序来自同一份 EXE，SHA-256 相同。两者的绝对路径不同，桌面观察策略只选择安装后的程序。

## 准备制品

在 Windows 的项目根目录运行以下命令。输出目录须为空。脚本使用 Windows 自带的 .NET Framework 4.x x64 C# 编译器，并显示本次构建的 ZIP 和 EXE 摘要。

```powershell
./backend/fixtures/project-release/desktop-session-pilot/Build-Pilot.ps1 -OutputDirectory .local/pdr18-artifact
```

将 `nt-desktop-pilot.zip` 作为 Windows amd64 桌面单元的制品，保存版本组合和固定计划。选试点资产，按[人工 EXE 安装说明](../../../../docs/backend/implementation/windows-installers.md)导出安装定义，创建当前用户的批准策略，登记交接。策略使用 `scope=user`、`manualOnly=true`、`actions=["install"]` 和本次构建的成员摘要。

| 策略字段 | 取值 |
| --- | --- |
| `member` | `NtDesktopPilotSetup.exe` |
| `publisher`、`version` | `Next Terminal test fixtures`、`1.0.0` |
| `uninstallKey`、`registryView` | `NtPdr18DesktopPilot`、`Registry64` |

## 在试点用户桌面验收

1. 解压同一份 ZIP 到试点用户的独立临时目录，核对 EXE 的 SHA-256。双击 `NtDesktopPilotSetup.exe`，选择 **Install pilot**，看到 **Installation complete** 后关闭向导。用原定义执行 `reconcile`，将安装记录导入同一计划。
2. 安装后的文件为 `%LOCALAPPDATA%\NtPdr18DesktopPilot\NtDesktopPilot.exe`。核对摘要，在 `policy.json` 中填写当前项目、计划和资产的 UUID、计划快照摘要、该文件展开后的完整路径及 SHA-256。按桌面观察工具的命令登记公钥，由操作员在计划中核对指纹。
3. 保持程序关闭，从计划获取一次挑战，在同一 Windows 用户会话中执行 `observe`。导入签名报告后应看到程序未运行。双击已安装的程序，保留应用窗口，重新获取挑战并观察，应看到程序正在运行。若仅打开 ZIP 中的安装向导，批准路径对应的程序仍应显示未运行。
4. 关闭应用，再用新的挑战验证未运行。在计划中撤销试点授权，使用原策略执行 `forget` 释放本机试点密钥。再次运行独立临时目录里的安装向导，选择 **Remove pilot**，确认 **Removal complete**。
5. 核对安装目录和当前用户卸载键均已移除。按需保存安装器交接、复核、运行与停止的签名报告及服务端验证结果。审批、归属与资产标识始终取自本次测试计划。

将项目中 `scripts/desktop-session` 下的 [nt-desktop-session.ps1](../../../../scripts/desktop-session/nt-desktop-session.ps1) 和 [DesktopProcess.cs](../../../../scripts/desktop-session/DesktopProcess.cs) 一起复制到试点用户的独立目录。在该目录打开 PowerShell 7.2 或更高版本，按流程分别执行以下命令。每次采集使用新下载的挑战和新的报告文件名。

```powershell
./nt-desktop-session.ps1 -Action enroll -Policy ./policy.json -OutputFile ./enrollment.json
./nt-desktop-session.ps1 -Action observe -Policy ./policy.json -Challenge ./challenge-running.json -OutputFile ./report-running.json
./nt-desktop-session.ps1 -Action forget -Policy ./policy.json
```

试点项目、导出的安装定义、本机策略和下载的挑战依赖各自的实例及有效期。手工向导的安装结果和签名观察结果分别在计划中核验。
