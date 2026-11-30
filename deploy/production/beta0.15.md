# Puppeteer beta0.15

beta0.15 修复了旧版 Linux 主机提交网页升级后一直显示“等待独立进程”的问题，并修复了部分 Docker Compose v2 部署无法接管 RDP 共享盘的问题。平台镜像面向 Linux amd64。签名更新目录支持从 **beta0.14** 直接升至本版。数据库结构版本为 165，系统能力修订号为 135。

## 升级前能看到什么

- 从本版开始，网页预检、正式提交、自动准备和维护窗口升级都会在创建任务前检查宿主机的 Python 版本，并用正式升级所需的 systemd 参数启动一个只运行 `/bin/true` 的临时服务。如果条件不足，管理员能看到具体原因并打开手动升级说明，此次请求不会留下一条 `queued` 记录。
- 使用标准 RDP 图形组件的受管部署，可识别 Docker Compose 将 `/dev/fuse` 展开为短字符串或对象的两种形式。更新宿主机执行器后，可在共享盘管理页面重新预检。先前停用的共享盘需由管理员手动启用。[共享盘登记与检查](https://github.com/lifeye-sh/Puppeteer/blob/beta0.15/docs/RDP-DRIVE-AUTO-DEPLOYMENT.md)

## 已有部署怎样升级

1. **查看提醒。** beta0.14 的管理员可到「系统运维 → 系统更新」选择 Beta 渠道，点击「检查更新」。开启自动检查的实例会在下次成功检查时取得签名目录，默认每日一次。登录工作台的用户可看到新版提示及更新说明，管理员还可从提醒进入「管理升级」。[系统更新说明](https://github.com/lifeye-sh/Puppeteer/blob/beta0.15/docs/SYSTEM-UPDATES.md)
2. **选择升级方式。** 标准受管部署可在支持的宿主机上按现有网页流程升级。beta0.14 的执行器尚无本版的启动能力预检。如果宿主机的 `python3` 低于 3.9，或 `systemd-run` 已报 `Unknown assignment Restart=on-failure`，请选择下方手动升级。安装 beta0.15 并更新宿主机执行器后，新预检才会用于后续升级。在仍需手动升级的主机上，可保留「自动检查」，将「自动准备与维护窗口」中的执行策略设为「关闭」。
3. **安排维护窗口。** 正式升级会中断远程连接，在切换版本前备份配置、数据库和应用数据。为备份预留空间，记录升级脚本输出的备份位置。更早版本按各版本说明先升级到 beta0.14，再升级到 beta0.15。[升级与恢复](https://github.com/lifeye-sh/Puppeteer/blob/beta0.15/docs/UPGRADE.md)

## Linux amd64 手动升级包

在本页附件下载 `puppeteer-beta0.15-manual-linux-amd64.tar.gz` 及同名的 `.sha256` 文件。手动脚本支持宿主机 Python 3.6 及以上版本，要求 Docker Compose v2 的 `up` 命令支持 `--wait-timeout`。在两个下载文件所在目录执行校验、解压和预检。

```bash
sha256sum -c puppeteer-beta0.15-manual-linux-amd64.tar.gz.sha256 &&
  tar -xzf puppeteer-beta0.15-manual-linux-amd64.tar.gz &&
  cd puppeteer-beta0.15-manual &&
  sha256sum -c SHA256SUMS &&
  sudo bash upgrade-puppeteer.sh --dir /opt/puppeteer --version beta0.15 --check
```

如果预检报告已有独立升级任务，先在解压目录执行 `sudo ./puppeteer-upgrade-queue --dir /opt/puppeteer` 检查。只有管理员手动提交、可核实尚未开始的原任务可由工具取消。确认取消时，填写检查结果中的原任务 ID 和原目标版本，例如已排队任务的目标可能是 `beta0.14`。工具保留原记录，自动准备、维护窗口和已开始执行的任务应按原状态处理。[排队任务的处理步骤](https://github.com/lifeye-sh/Puppeteer/blob/beta0.15/docs/UPGRADE.md#网页任务停留在-queued准备改走手动升级)

如果当前安装的是 beta0.12，原网页任务的目标是 beta0.14，取消原任务后，可先用本包的 `upgrade-puppeteer.sh --dir /opt/puppeteer --version beta0.14 --check` 检查第一步升级。通过后在维护窗口以 root 执行同一脚本和参数并去掉 `--check`。确认 `installed-version` 已是 `beta0.14`，再按上方命令预检 beta0.15。

当已安装版本为 beta0.14 且上述预检通过后，在选定的维护窗口执行以下命令。使用自定义安装目录时，两处均替换 `--dir`。

```bash
sudo bash upgrade-puppeteer.sh --dir /opt/puppeteer --version beta0.15
```

本页还提供四个组件的固定镜像摘要清单、安装与升级脚本，以及 Linux amd64 Agent 和校验文件。浏览器用户在服务端升级后刷新工作台即可。需要更新主机 Agent 的管理员可将本次二进制发布到本站已配置的 TUF 签名更新仓库。[Agent 更新](https://github.com/lifeye-sh/Puppeteer/blob/beta0.15/deploy/production/operations.md)

## 验证范围

隔离回归分别模拟了 Python 过旧、systemd 拒绝临时服务属性以及两项同时失败。预检和提交都会返回失败原因，任务日志与 runner 目录均未创建。恢复两项能力后，同一请求可重新预检并提交。Linux 手动升级兼容性覆盖 Python 3.6.8，共享盘登记覆盖 Docker Compose v2.23.3 的设备短字符串表示。
