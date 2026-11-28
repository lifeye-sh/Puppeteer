# 主机共享环境准备

在“项目与发布中心 → 配置 → 部署单元 → 发布计划 → 计划详情 → 主机共享环境准备”选择目标资产。来源列表来自该资产已认证的 Agent，只显示本机管理员为当前项目及单元授权的条目。

1. 项目所有者在环境权限中为维护者授权“准备主机共享组件”，并指定独立审批人。申请人创建准备计划，审批人核对目标、组件、固定来源及准备计划摘要。
2. 由申请人显式执行已批准的准备计划。每次准备固定发布快照、项目版本、资产及绑定版本和本机组件。配置、来源或权限变化会阻断执行。主机准备与正在进行的发布共用资产互斥。
3. 已安装的组件通过宿主系统的名称和版本或角色状态核实。新安装的软件包先核对固定摘要和系统包身份。每次安装前同步写入本机私有回执，即使控制端丢失响应，重复请求也只观察已登记的尝试。
4. 遇到“等待主机重启”，由运维按维护窗口安排主机重启，再点击“只读重检”。只有主机启动标识发生变化且目标组件已就绪才结束等待。遇到“结果未知”，可检查主机包管理器和本地准备目录；重检沿用原请求和资产绑定。等待、运行和未知状态均保留该资产的占用。恢复备份会撤销待执行的旧审批，将可能产生过副作用的尝试隔离为未知。

## 本机组件来源

管理员先用设备的系统身份运行 `nt-agent --init-host-preparation-directory <新的绝对目录>`。Linux 使用 root，Windows 使用 LocalSystem。此命令新建本机私有目录，存储可读的软件包和请求回执。该目录独立于应用发布目录。随后将条目加入设备私有配置的 `hostPreparations` 数组，保存并让 Agent 重新连接。每个条目的 `directory` 只保存在本机，`scope` 含实际 `projectId`、`unitId`、`kind`、`package` 和下表所需的固定字段。

| kind | 来源及校验 |
| --- | --- |
| `windows-feature` | Windows 本机组件存储。可选 `IIS-WebServerRole`、`IIS-StaticContent`、`IIS-ASPNET45`、`NetFx4Extended-ASPNET45`。系统服务检查状态，按需启用组件及其依赖，使用 `-NoRestart -LimitAccess`。 |
| `debian-runtime`、`debian-library` | 在可信发行仓库取得 DEB 及可信 SHA-256；将文件保存为 `<sha256>.deb`。条目固定包名、`version` 和 `sha256`。支持 Node.js、Python、Go、默认无头 JRE、带版本的大版本 .NET 运行时和以 lib 开头的依赖包。Agent 核对文件所有者、摘要、包名、版本、架构，用 dpkg 模拟检查后安装。缺失依赖可按各自固定来源单独准备。 |
| `windows-runtime-msi` | 将已验证发行者签名的运行时离线包保存为 `<sha256>.msi`。条目固定运行时类型、`version`、`sha256` 和大写带花括号的 MSI `productCode`。Agent 检查 Authenticode、产品代码、产品版本和内嵌包体，调用固定 Windows Installer 入口。返回 3010 时记录待重启，以本机安装产品状态和版本重检。可登记的类型为 nodejs、python、dotnet、java、go。 |

本机配置例子中的两个 UUID 应替换为该资产实际授权的项目和部署单元。

```json
{
  "hostPreparations": [
    {
      "directory": "C:\\NT-Release-Shared",
      "scope": {
        "projectId": "11111111-1111-4111-8111-111111111111",
        "unitId": "22222222-2222-4222-8222-222222222222",
        "kind": "windows-feature",
        "package": "IIS-WebServerRole"
      }
    }
  ]
}
```

迁移 147 保存固定申请、审批、期限、状态和版本。API 在 `GET/POST /api/projects/{id}/plans/{planId}/targets/{assetId}/host-preparations` 列出或创建计划，在 `POST /api/projects/{id}/host-preparations/{preparationId}/{action}` 处理 approve、reject、cancel、apply、check。动作提交版本与摘要。审计记录只包含关联 ID、摘要和状态。

## 2026-11-24 验收

| 环境 | 结果 |
| --- | --- |
| 一次性 Debian 容器、隔离 PostgreSQL、产品 HTTP API、TLS Agent | 真实 dpkg 安装固定无脚本 DEB，操作入口验证来源白名单、准备与审批权限、禁止自审、幂等创建、执行后复核版本、阻止重复安装及资产锁。第二轮注入待重启标记，原启动周期内重检继续等待并保留占用。 |
| Debian 12 独立 Hyper-V 来宾 | Debian python3 `3.11.2-1+b1`，发行包 SHA-256 `33f6dafbd1a6902d9063172ec7dbd4b2225e12009e0d7ec5c933a72c2f5f3b74`。基于已安装版本，在一次性来宾创建重启要求，申请及重检均进入等待。运维重启来宾后，boot ID 从 `d839eeaf-9243-43d7-a111-13f138cc98e0` 变为 `b7aca0e3-717c-45ff-9309-f5a62b095f01`，只读重检在 0.03 秒内返回 ready；专用目录已清理。 |
| work Windows 11、LocalSystem | 实际读取已启用的 IIS-WebServerRole。本机 apply、重复 apply 和只读 check 均返回 ready，6.14 秒完成，清理专用目录。首次启用原本禁用的 IIS 角色和真实厂商 MSI 安装不在此次 Windows 实机记录内。 |

复验入口为 `TestProjectSharedHostPreparation`、`TestDebianHostPreparationAcrossBoot` 和 `TestWindowsExistingIISHostPreparation`。后两者分别需要一次性 Hyper-V 来宾和已启用 IIS 的 LocalSystem 测试机。Linux 原生重启日志位于 `.local/pdr/phase1-lab/linux-vm-checks/prep-before.log` 和 `prep-after.log`。

Windows 只读介质验收另在开发主机通过 `TestWindowsPinnedRuntimeMedia`（36.14 秒）。Node.js 官方 x64 MSI 版本为 22.14.0、ProductCode 为 `{EA4A8E4A-F5BF-454F-B107-666BE3F30608}`、SHA-256 为 `2c0cc97ec64c1e4111362e1e32e0547fd870e4d9c79ec844c117da583f21b386`。Agent 成功校验签名、摘要、产品标识和内嵌 cabinet，拒绝了替换的 ProductCode。该项验收读取原始介质，未更改系统安装状态。[Node.js 官方摘要](https://nodejs.org/dist/v22.14.0/SHASUMS256.txt)

Windows 首次 Node 22.14 MSI 安装另有显式授权驱动。试点 work 的只读检查发现可解析的 node 命令和已有的 `C:\Program Files\nodejs`，触发首次安装拒绝条件，未执行安装或卸载。开发机以只读方式验证完整机器盘点（3.05 秒），并通过机器 PATH 已有 Node、默认目录已存在、同族 MSI、同 ProductCode、其他 Node 注册、待重启、盘点不完整等 8 项拒绝回归。仅在独立、满足首次安装条件的 LocalSystem 环境下才能进一步验证实际安装与按 ProductCode 卸载。[驱动与拒绝回归](../../../backend/internal/platform/projecthostprep/node_install_windows_test.go)

Go 备用试点使用官方 `go1.27.4.windows-amd64.msi`（66,203,648 字节），低于主机准备本地介质的 1 GiB 上限。Google LLC Authenticode 签名有效，SHA-256 为 `ae9e383a027ac83c227efd0be3173bf98bccfa5d966a206dff7998f4a3d8449c`，固定 ProductCode 为 `{9FEBB373-7C3F-4693-A296-BEBB83EDF4A4}`，UpgradeCode 为 `{22EA7650-4AC6-4001-BF29-F4B8775DB1C0}`。已核对包内 24 个 CAB 和环境变量表，并以正式 Agent 的校验函数只读验证安装源（7.02 秒）。`TestWindowsFirstGoMSIHostPreparation` 会核对升级家族、32/64 位注册表、默认安装目录、机器与 LocalSystem 用户的 PATH/GOPATH 及挂起重启，发现冲突即停止。通过预检后才允许以新请求安装；卸载需要本次持久声明与固定身份相符。结束时比较已安装产品和环境变量基线。[Go 官方发布与摘要](https://go.dev/dl/#go1.27.4)

work Windows 11 的 Go 首次安装只读预检返回 `productState=-1`，同族产品、相关注册、现有目录和 PATH 冲突均为 0，`pendingReboot=true`。驱动在安装前退出，保留现有 IIS 和 Hosting Bundle。预检的重启证据来自 CBS、Windows Update 或 Session Manager 的待重命名文件项。当前 Windows 实证包括已启用角色的申请与重复核实、项目专用运行时包和真实 MSI 只读身份核验。主机级 MSI 首装和安装器返回 3010 仍待适用的试点条件。[一期工作包与阶段门槛](../../CROSS-PLATFORM-PROJECT-RELEASE-CENTER-IMPLEMENTATION-PLAN.md)
