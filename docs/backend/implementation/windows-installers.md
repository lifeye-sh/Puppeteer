# Windows 安装包与重启复核

### 在发布中心登记安装结果

在固定计划详情下载定义时，发布中心保存文件的 SHA-256、目标资产、原导出人、审批和到期时间。请保留下载文件的原始字节。目标机执行后，原导出人可在“本机安装结果登记”导入工具保存的 journal JSON，或保存并导入 `reconcile` 返回的完整 journal。首次登记须在定义到期前完成。需要重启时先登记 `reboot_pending`，在重启后导入同一 journal 的复核结果。新的重启请求时间也可单独登记。

登记展示操作员报告的软件、资产、操作、期望版本、检测版本及状态。重复导入同一结果沿用已有记录。有效期结束后可复核已登记的运行。登记操作在项目和资产权限下进行并写入审计，部署门槛仍使用受控 Agent 的运行回执。

发布计划详情中的“下载 Windows 安装定义”按目标资产导出冻结的制品、计划和快照摘要。该入口支持 Windows 文件分发和桌面单元。制品 ZIP 只放一个独立的 MSI 或 EXE，压缩后最大 32 MiB，安装文件最大 128 MiB。EXE 可以按本机策略静默执行，也可以交由操作员使用向导。环境变量不参与本机安装。服务端每次导出都校验部署、资产和审批权限，并记录审计事件。需要审批的环境由原申请人持有效审批导出。

## 首次配置

1. 将仓库内 `scripts/windows-installer` 的脚本放在目标机受信任的工具目录。机器级使用管理员保护的目录和已提升的 PowerShell 7.2 或更高版本，用户级使用目标用户的普通 PowerShell。
2. 在发布计划详情选择资产，下载定义 JSON。按定义中的 `artifactId` 从项目制品页取得 ZIP。导出有效期至多 15 分钟，需要审批时还受审批到期时间限制。
3. 在目标机运行初始化。输出给出本机名、当前用户 SID 和专用策略文件路径。

```powershell
./nt-windows-installer.ps1 -Action initialize -Scope machine -Product accounting
```

4. 本机软件负责人核对资产、快照和制品，将批准的策略写入上述 `policyFile`。机器级目录仅允许 Administrators 和 SYSTEM，用户级还允许该用户。定义摘要对**下载文件的实际字节**计算，安装文件摘要从已验真的软件分发渠道取得。策略在本地独立维护。每次授权可将 `actions` 限定到本次实际操作。

```json
{
  "format": "nt-local-software-policy-v1",
  "scope": "machine",
  "product": "accounting",
  "computer": "QA-WIN11",
  "assetId": "填入计划目标资产的 UUID",
  "definitionSha256": "填入已批准的安装定义文件的 SHA-256",
  "member": "Accounting.msi",
  "memberSha256": "填入已批准的安装文件 SHA-256",
  "uninstallKey": "{填入此版本真实的 MSI ProductCode}",
  "upgradeCode": "{填入 MSI UpgradeCode}",
  "registryView": "Registry64",
  "publisher": "示例软件公司",
  "version": "2.0.0",
  "actions": ["install"]
}
```

可用 `Get-FileHash -Algorithm SHA256 -LiteralPath .\definition.json` 计算已核对的文件摘要。用户级策略使用 `"scope": "user"`，并指定初始化输出的 `userSid`。需要指定签名者时，加入 `signerThumbprint`，工具会同时核对 Authenticode 信任状态和证书指纹。

MSI 使用真实 Property 表中的 ProductCode、UpgradeCode、Manufacturer 和 ProductVersion 核对身份。Windows Installer 发现同一 UpgradeCode 下已安装的旧 ProductCode 时，策略须在 `previousProductCodes` 数组中批准该产品。多个已注册版本、不同软件族或检测范围不一致需要人工复核。包自身须支持所批准的升级、降级和安装范围。

EXE 策略用稳定的 Windows 卸载注册表子键名作为 `uninstallKey`，并将 `member` 设为实际 EXE 文件名。对每个允许的动作指定厂商确认的独立参数。以下为厂商约定示例，实际使用时按软件文档核对静默、抑制重启、结果码和卸载能力。

```json
{
  "actions": ["install", "repair"],
  "silentNoRestart": true,
  "arguments": {
    "install": ["/quiet", "/norestart"],
    "repair": ["/repair", "/quiet", "/norestart"]
  },
  "successCodes": [0],
  "rebootCodes": [3010]
}
```

EXE 的静默修复和卸载须使用该版本已核对的同一个安装文件，并提供相应厂商参数。

## 人工安装或升级 EXE

本机策略设置 `"manualOnly": true`，在 `actions` 中批准 `install` 或 `upgrade`。首次安装要求软件尚未登记，升级要求已登记版本低于目标版本。卸载操作见下文的人工卸载流程。

1. 在目标机使用原安装定义、策略和制品 ZIP 执行已批准的动作，保存输出。例如首次安装时运行以下命令。升级时将动作改为 `upgrade`。

   ```powershell
   $target = @{ Scope = 'user'; Product = 'accounting'; Definition = '.\definition.json' }
   ./nt-windows-installer.ps1 @target -Action install -Archive .\accounting.zip > .\handoff.json
   ```

2. 在计划详情的“本机安装结果登记”导入 `handoff.json`。在定义有效期内看到“已交接，等待人工操作”后再操作向导。交接记录保存交接前的版本、资产、制品摘要及本地策略摘要。
3. 在目标用户的 Windows 会话中，从同一 ZIP 提取本机策略指定的 EXE 到受信任目录，用 `Get-FileHash -Algorithm SHA256 -LiteralPath .\Accounting.exe` 核对 `memberSha256`，然后由操作员打开该文件并完成向导。
4. 使用原定义和策略复核并保存第二份记录。目标版本登记到策略指定的注册表位置后，工具返回 `manual_verified`。仍在等待时可稍后复核。将复核记录导入同一计划，页面将显示交接前版本和复核时检测到的版本。

   ```powershell
   ./nt-windows-installer.ps1 @target -Action reconcile > .\verification.json
   ```

若放弃本次交接，先在本机结束向导，再用原定义和策略执行 `./nt-windows-installer.ps1 @target -Action cancel-handoff > .\cancelled.json`。如果已登记过交接记录，可导入取消记录。若首次登记时定义已过期，且本机仍在等待人工操作，可取消交接后重新下载并批准定义。软件的当前登记版本可用 `check` 查询。

发布中心按操作员导入的顺序登记交接、复核或取消。版本复核表示本机检测到指定发布者和版本。如需核实程序是否已在目标用户的桌面启动，请按[桌面会话采样指南](windows-desktop-session.md)登记独立的运行记录。

后端使用 Windows 工具生成的记录校验安装、升级和卸载的交接、复核与取消，并通过 PostgreSQL 和 HTTP 导入测试检查权限、导入顺序和重复提交。[测试记录](../../../backend/internal/application/testdata/installer-journals)

## 人工卸载 EXE

1. 在目标资产的固定计划下载新的 Windows 安装定义。在本机策略中设置 `"manualOnly": true` 和 `"actions": ["uninstall"]`。核对软件的安装范围、发布者、卸载注册表子键及批准卸载的版本。用户级软件由同一个 Windows 用户操作。
2. 用原制品 ZIP 登记交接。以下示例针对用户级软件 `accounting`。

   ```powershell
   $target = @{ Scope = 'user'; Product = 'accounting'; Definition = '.\definition.json' }
   ./nt-windows-installer.ps1 @target -Action uninstall -Archive .\accounting.zip > .\handoff.json
   ```

   已安装版本与策略匹配时，工具生成 `manual_required` 记录。首次检测就已缺失时，工具返回 `already_absent`，本次流程到此结束。
3. 在定义有效期内，将 `handoff.json` 导入发布计划的「安装与任务」。确认页面已登记待卸载后，由目标用户通过 Windows 的已安装应用列表或厂商卸载向导完成卸载。
4. 执行 `./nt-windows-installer.ps1 @target -Action reconcile > .\verification.json`。工具确认批准位置的卸载登记已消失时，生成 `manual_verified`，记录中同时含有 `"absenceConfirmed": true` 和 `"detectedVersion": null`。将这份文件导入同一计划即可查看结果。若仍能检测到程序，或检测遇到权限、发布者、版本等问题，请核对目标机后再复核。

若决定放弃待办，执行 `cancel-handoff` 并将取消记录导入该计划。取消交接后，可用 `check` 查询目标机上的实际安装状态。

## 执行与恢复

```powershell
$target = @{ Scope = 'machine'; Product = 'accounting'; Definition = '.\definition.json' }
./nt-windows-installer.ps1 @target -Action check
./nt-windows-installer.ps1 @target -Action install -Archive .\accounting.zip
./nt-windows-installer.ps1 @target -Action reconcile
```

`check` 按批准的注册表视图、用户或机器范围读取 Publisher 和数值型 DisplayVersion，返回 `absent`、`installed` 或 `version_drift`。安装后也通过这项检测确认结果。安装、升级、修复、卸载和降级分别使用 `install`、`upgrade`、`repair`、`uninstall` 和 `downgrade`。已有软件时须明确选择升级或降级。修复和卸载要求当前版本与批准版本相同。重复安装相同版本、重复卸载已移除的软件均可安全重试。

本机工具在启动安装进程前持久化操作、计划、摘要、旧版本及启动时间。相同软件身份共用互斥锁。MSI 使用 `/qn /norestart` 及与范围一致的参数。结果保存在受保护的本机 `journal.json` 中，也作为 JSON 输出，可按 `planId` 与导出审计对照。

| 返回状态 | 操作员处理 |
| --- | --- |
| `succeeded` | 已检查期望版本，卸载操作则已确认目标消失。 |
| `reboot_pending` | MSI 返回 3010、1641 或 EXE 返回约定重启码。按本机维护窗口安排重启，之后用原定义和策略执行 `reconcile`。 |
| `running` | 进程回执缺失，同一次开机期间保持原状态。复核操作只读取现场，不重新启动软件安装。 |
| `recovered_by_detection` | 机器已重新启动，安装回执缺失，当前注册状态与原操作目标吻合。 |
| `failed`、`failed_to_start`、`detection_failed` | 按退出码、安装器日志和登记状态排查。取得新的定义与本地授权后重试。 |

等待重启或恢复期间请保留原定义和策略。过期定义仍可查询和复核已有操作。启动一次新操作需要有效定义。目标机离线后以已下载定义的有效期及本机批准为准，后续服务端权限变化在下一次导出时生效。

默认由维护员安排重启。希望通过工具发起本机重启时，在**机器级安装前**的本地策略中加入 `maintenanceReboot`，并写明一次性 UTC 开始和结束时间。例：`{"startsAtUtc":"2026-12-06T02:00:00Z","endsAtUtc":"2026-12-06T02:15:00Z"}`。工具逐字节核对原策略，事后更改窗口会阻止执行。

```powershell
./nt-windows-installer.ps1 @target -Action preview-reboot
./nt-windows-installer.ps1 @target -Action request-reboot
```

预览只读。维护员主动执行 `request-reboot` 时，只有本机在本次开机期间记录了 `reboot_pending`，且已经到达开始时间、尚未到达结束时间，才会请求一次计划内重启。工具先写入持久检查点，再调用 Windows 的本机非强制重启。重复调用返回 `reboot_already_requested`。Windows 拒绝请求或应用阻止重启时，保留检查点，由维护员复核。真实重启后仍需要手动运行 `reconcile` 核对安装版本。[Windows shutdown 命令](https://learn.microsoft.com/en-us/windows-server/administration/windows-commands/shutdown)

Windows 原生回归命令为 `pwsh -NoProfile -File scripts/windows-installer/Test-WindowsInstaller.ps1`。脚本创建独立的 MSI 元数据夹具，编译和运行返回指定退出码的无副作用 EXE，并通过实际操作入口测试同次启动期间的防重与复核。用隔离文件模拟注册的版本及启动标识，还会通过同一 CLI 验证 3.0 降至 2.0、卸载授权、错版本拒绝、重复卸载、1603 失败保留，以及重启后检测吻合和漂移。回执丢失的恢复规则另有状态转换用例覆盖。

MSI 结果码和安装范围遵循微软定义。[返回码](https://learn.microsoft.com/en-us/windows/win32/msi/error-codes) · [安装器命令行](https://learn.microsoft.com/en-us/windows/win32/msi/standard-installer-command-line-options) · [按用户安装](https://learn.microsoft.com/en-us/windows/win32/msi/msiinstallperuser)
