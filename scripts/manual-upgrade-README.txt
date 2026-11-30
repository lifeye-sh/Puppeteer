Puppeteer @VERSION@ 手动升级包（Linux amd64）

适用于官方脚本创建的标准部署。宿主机需要 root、Python 3.6 或更高版本、systemd 和支持 --wait-timeout 的 Docker Compose v2。升级脚本从目标版本的 GitHub 标签读取正式清单，按摘要从 Docker Hub 下载镜像。

在宿主机的独立终端操作。请在仅管理员可写的目录中，用发行页提供的校验文件核对压缩包，再解压：

  sha256sum -c puppeteer-@VERSION@-manual-linux-amd64.tar.gz.sha256
  tar -xzf puppeteer-@VERSION@-manual-linux-amd64.tar.gz
  cd puppeteer-@VERSION@-manual
  sha256sum -c SHA256SUMS

正常升级

  sudo bash ./upgrade-puppeteer.sh --dir /opt/puppeteer --version @VERSION@ --check

此命令核对部署、已有升级事务以及目标清单。发布索引中可直接升级的最低来源版本为 @MIN_SOURCE@。低于该版本时，请按对应发布说明先完成中间版本升级。预检通过后，在维护窗口执行：

  sudo bash ./upgrade-puppeteer.sh --dir /opt/puppeteer --version @VERSION@

脚本在停机前拉取固定摘要镜像，随后停止业务、备份数据并切换版本。已有连接会断开。出现错误时，保留脚本打印的阶段、备份和工作目录。成功后核对 /opt/puppeteer/installed-version 和管理页“系统运维 → 系统更新”。

处理旧版网页任务一直停在 queued 的情况

仅当宿主机无法启动独立升级进程，且管理员决定放弃原先提交的手动网页任务时，使用以下步骤。以 root 执行只读检查：

  sudo ./puppeteer-upgrade-queue --dir /opt/puppeteer

核对输出中的 task、source、target 和 stage。只有仍处在首次 queued、未启动准备或恢复的手工任务可以取消。确认要取消后，输入只读检查显示的原任务 ID 及原目标版本：

  read -r -p '要取消的原任务 ID：' task
  read -r -p '该任务原来的目标版本：' target
  sudo ./puppeteer-upgrade-queue --dir /opt/puppeteer --cancel-queued --task "$task" --target "$target"

工具重新取得原升级锁，验证签名计划和任务记录，成功后写入人工取消原因。任务目录、历史和索引防回退记录保留。若工具拒绝，保留错误和升级记录并按原任务状态处理。取消成功后按“正常升级”进行预检。

在旧宿主机上可保留系统更新的“自动检查”以接收提醒，执行策略选“关闭”。如需使用网页升级，宿主机需提供 Python 3.9 或更高版本，且能够按升级器所需的完整 systemd 参数创建临时服务。
