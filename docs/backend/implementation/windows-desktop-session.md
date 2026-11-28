# 查看桌面程序在指定 Windows 会话内的运行状态

安装向导复核回答“装了哪个版本”。桌面采样回答“这个用户在这个时间点是否运行了指定程序”。两条记录都可以在发布计划详情的「安装与任务」查看。

## 准备目标桌面

1. 操作员打开固定的 Windows 桌面或文件分发计划，展开「安装与任务」，在「桌面会话运行记录」选择「授权一次采样」和目标资产。
2. 展开「首次使用：准备目标桌面」，下载两个工具文件和此目标的策略模板。把三份文件放在目标用户能访问的本地固定磁盘目录中。如果系统要求下载的脚本经过签名，请从组织认可的软件分发渠道取得已批准的工具版本。
3. 填写模板中的 `executablePath`（安装后的 EXE 绝对路径）和 `executableSha256`（经核准的 EXE 文件摘要）。先从可信的构建产物核对该摘要，选择安装后实际运行的程序。项目、计划、资产和快照由页面填好。
4. 目标用户登录自己的活动 Windows 桌面，在该目录打开 PowerShell 7.2 或更高版本，执行登记命令。

```powershell
./nt-desktop-session.ps1 -Action enroll -Policy ./desktop-policy.json -OutputFile ./desktop-enrollment.json
```

把登记文件交给操作员。操作员应在已确认属于所选资产和用户的桌面会话中核对终端显示的完整公钥指纹，或通过已确认身份的独立渠道核对该指纹。资产与桌面公钥的关联以这次核对为依据。签名私钥由 Windows 保存在当前用户下。换用另一个 Windows 登录会话时，需要重新登记。

## 授权并查看采样

1. 操作员在同一对话框选择登记文件，核对 Windows 用户、会话和程序摘要，然后填写刚核实的指纹。需要生产审批的环境，由原申请人持当前计划的有效审批操作。
2. 选择「生成并下载授权」，把授权文件交给刚才登记的用户。页面显示具体到期时间，最长五分钟，生产审批更早到期时以审批到期时间为准。
3. 目标用户在同一个活动桌面运行下列命令。每次采样请使用新的输出文件名。

```powershell
./nt-desktop-session.ps1 -Action observe -Policy ./desktop-policy.json -Challenge ./desktop-challenge.json -OutputFile ./desktop-report.json
```

4. 原操作员在计划中选择「导入签名采样」。验签通过后，记录显示「采样时正在运行」或「采样时未运行」，并显示采样时间。两次采样之间，程序可以启动或退出。若要检查安装向导完成后的变化，请另发一次授权。

如果输出提示程序文件或会话无法核实，请检查目标路径、核准摘要和当前用户会话后重试。授权已过期或已用过时，回到计划重新生成授权。结束使用后，目标用户可在原登录会话中清理这份策略的本机签名密钥。

```powershell
./nt-desktop-session.ps1 -Action forget -Policy ./desktop-policy.json
```

## 在指定的用户会话启动程序

在「安装与任务」选择桌面操作授权，将动作设为「启动程序」，使用同一次 Windows 登录的登记文件和核对过的公钥指纹。目标用户打开自己的普通 PowerShell，输入通过独立渠道核实的发布中心 HTTPS 地址并执行以下命令。工具向这个服务提交本机签名以领取一次性授权。服务会再次检查操作、有效期、原操作员的项目及资产权限，以及生产环境审批。

```powershell
./nt-desktop-session.ps1 -Action launch -Server https://release.example.org -Policy ./desktop-policy.json -Challenge ./desktop-challenge.json -OutputFile ./launch-result.json
```

组件在当前用户的活动桌面打开策略指定的程序，启动前锁定路径并复核程序摘要。若该用户的该会话中已经运行了同一个程序，工具返回运行中。将生成的签名记录导入计划。已领取的授权只能用于这一次操作，遇到网络中断可先通过普通采样核实程序状态。

启动结果写入后，请保留工具窗口，直到它启动的程序退出。下一次普通采样可以区分仍在运行、正常退出以及异常退出。提前关闭观察窗口会中止退出码记录。只有检测到指定映像且属于指定用户和会话时才显示运行中。

选择「登录时启动」并把配套的本机登录模块和启动脚本放在同一目录后，由目标用户使用 `-Action enable_login` 领取对应授权。成功回执显示「已启用，等待登录」。下一次 Windows 登录会在用户桌面上按本机批准的程序路径和摘要执行。再次核实实际运行状态时，用新会话的公钥登记申请采样。

默认使用 Windows 认可的服务器证书。使用企业私有证书中心时，目标用户可通过独立渠道核验根证书文件，再传入 `-CAFile .\organization-root.cer`。此设置只用于本次请求，继续验证服务器名称、证书链、有效期和吊销状态。私有证书中心的吊销列表须可达。

## Windows 与发布中心联动回归

使用隔离 PostgreSQL 和新的空交换目录。在测试容器把 `29819/tcp`（HTTPS）和 `29820/tcp`（吊销列表）分别发布到宿主机回环地址的独立端口。设置 `NT_TEST_DATABASE_URL` 指向测试数据库，`NT_DESKTOP_TEST_EXCHANGE` 指向挂载的交换目录，`NT_DESKTOP_TEST_ORIGIN` 设为对应的 `https://127.0.0.1:端口`，`NT_DESKTOP_TEST_CRL` 设为对应的 `http://127.0.0.1:端口/revocations.crl`。

在 `backend` 目录运行 `go test -count=1 -v ./internal/application -run '^TestDesktopNativeTLS$'`。同时在当前 Windows 用户的普通 PowerShell 执行 `Test-DesktopNativeTLS.ps1 -Exchange <宿主机上的同一目录> -Server <上述 HTTPS 地址>`。该用例通过真实 API 签发授权、本机 CNG 签名领取、运行 Windows 随附程序和登记真实登录快捷方式，并将结果导入计划。测试拒绝重复领取与重复导入，结束后撤销登录启动和本机密钥。交换目录内的测试公钥、签名记录与一次性授权可在测试结束后清理。
