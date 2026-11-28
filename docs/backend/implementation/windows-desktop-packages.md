# Windows 绿色软件与登录启动

固定 Windows 文件或桌面发布计划可配合目标用户自己的交互会话使用。计划、资产、程序路径与摘要由桌面策略关联。安装、桌面快捷方式、登录启动授权和某一时刻的运行状态分别记录。

## 展开或升级软件

从项目制品取得 ZIP 和其 SHA-256，从可信构建取得入口 EXE 的 SHA-256。将计划详情提供的工具放在同一受信任目录，使用目标用户的普通 PowerShell 7.2 或更高版本。ZIP 仅包含应用文件。支持最多 2,000 个条目，压缩包最大 128 MiB，展开后最大 512 MiB，单文件最大 128 MiB。

下面的例子在已有的目标策略中填入实际程序路径与摘要。先设置经核对的两个摘要，路径中的项目和资产沿用计划模板的值。

~~~powershell
$archive = '.\release.zip'
$archiveHash = '填写制品的64位小写SHA-256'
$imageHash = '填写入口EXE的64位小写SHA-256'
$entry = 'app.exe'
$policyFile = '.\desktop-policy.json'
$policy = Get-Content -LiteralPath $policyFile -Raw | ConvertFrom-Json -AsHashtable
$policy.executablePath = [IO.Path]::Combine(
    [Environment]::GetFolderPath('LocalApplicationData'), 'NextTerminalDesktop',
    $policy.projectId, $policy.assetId, 'versions', $archiveHash, $entry)
$policy.executableSha256 = $imageHash
$policy | ConvertTo-Json | Set-Content -LiteralPath $policyFile -Encoding utf8
Import-Module .\DesktopLogin.psm1
Install-DesktopPackage -PolicyPath $policyFile -Archive $archive -ArchiveSHA256 $archiveHash -EntryPoint $entry
New-DesktopShortcut -PolicyPath $policyFile
~~~

每个版本有自己的目录和经核对的 ZIP 副本。展开完成并核对入口程序后才发布该目录。重复展开会核对现有文件，内容被改写时会报错。快捷方式会检查整个绿色软件目录，包括程序附属库，再启动程序。同一项目、资产和入口相对路径的后续发布会更新原有快捷方式。需要回退时，使用旧版本的策略和 ZIP 再执行上述两条命令。保留仍被桌面或登录快捷方式引用的版本和缓存文件。

## 登录启动及撤销

操作员在固定计划中选择目标用户的公钥登记，领取一次登录启动授权。目标用户按计划详情的命令执行授权，并将签名结果交回操作员。工具在该用户可见的“启动”文件夹建立快捷方式。用户下一次登录时，启动器再次核对用户 SID、活动会话及程序摘要；同一程序已在该用户会话运行时保持现有实例。要核实当时的运行情况，请从计划中另发采样授权。[桌面授权与采样](windows-desktop-session.md)

目标用户可查看本机登记，或直接撤销登录启动。

~~~powershell
Import-Module .\DesktopLogin.psm1
Get-DesktopLogin -PolicyPath .\desktop-policy.json
Disable-DesktopLogin -PolicyPath .\desktop-policy.json
~~~

登录授权绑定程序版本。升级绿色软件后重新签发新版本的登录授权，或使用旧策略撤销旧授权。撤销后程序的普通桌面快捷方式仍可使用。用户手动删除“启动”快捷方式也会阻止下次自动启动。
