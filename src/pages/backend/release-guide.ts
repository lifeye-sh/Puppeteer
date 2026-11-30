type Chapter = {group: string; title: string; sections: {title: string; text: string}[]};
type Topic = {title: string; focus?: RegExp};

function releaseTopic(text: string): Topic {
    const trouble = /失败|未知|回滚|回退|恢复|超时|中断|报错|拒绝/;
    if (/kubernetes|k8s|Deployment/i.test(text)) return {
        title: '更新既有 Kubernetes Deployment 的容器镜像', focus: trouble.test(text) ? /拒绝授权或未收到确认/ : undefined,
    };
    if (/蓝绿|灰度流量|流量切换|摘流/.test(text)) return {title: '按比例把 HTTP 流量引向候选版本'};
    if (/Windows/i.test(text) && /容器|docker/i.test(text)) return {title: '发布 Windows 容器'};
    if (/Windows|IIS/i.test(text) && !/Linux/i.test(text) && /IIS|服务|站点|程序托管/i.test(text)) return {
        title: '发布 Windows 服务或 IIS 站点', focus: trouble.test(text) ? /健康检查失败时/ : undefined,
    };
    if (trouble.test(text)) {
        if (/未知|中断|超时/.test(text)) return {title: '核实未知结果，处理故障并恢复'};
        if (/回滚|回退|恢复/.test(text)) return {title: '失败、回滚和日常运维', focus: /主动回退/};
        return {title: '失败、回滚和日常运维', focus: /健康检查失败|派发后超时/};
    }
    if (/分批|晋级|Webhook|预约/i.test(text)) return {title: '从测试晋级、分批发布与外部触发'};
    if (/审批|预检|固定计划/.test(text)) return {title: '把测试版本发布到指定主机', focus: /对指定目标运行控制面预检|在「发布审批」提交请求/};
    if (/制品|上传|版本组合|GitHub|Jenkins|构建导入|ZIP/i.test(text)) return {title: '准备可追溯的制品'};
    if (/桌面/.test(text)) return {title: '在指定用户的桌面启动程序并取得回执'};
    if (/安装包|MSI|安装程序/i.test(text)) return {title: '安装、升级和登记本机结果'};
    if (/托管任务|定时任务/.test(text)) return {title: '固定运行条件并登记执行机'};
    if (/Compose/i.test(text)) return {title: '准备目标机和运行配置', focus: /Compose 应用/};
    if (/systemd|Linux/i.test(text) && !/Windows/i.test(text)) return {title: '准备目标机和运行配置', focus: /Linux 文件/};
    if (/创建项目|新建项目|空项目|组件和环境/.test(text)) return {title: '建立项目、组件和环境'};
    return {title: '用小P准备跨平台发布'};
}

/** Read the selected instructions from the same Markdown rendered by the Help page. */
export function releaseGuide(prompt: string, manual: readonly Chapter[]) {
    const topic = releaseTopic(prompt);
    for (const chapter of manual) {
        if (chapter.group !== '项目与发布') continue;
        const section = chapter.sections.find(item => item.title === topic.title);
        if (!section) continue;
        const lines = section.text.split(/\r?\n/).map(line => line.trim()).filter(Boolean);
        const structured = lines.filter(line => /^\d+\.\s|^-\s|^\|/.test(line));
        const selected = topic.focus ? structured.filter(line => topic.focus!.test(line)) : [];
        const fallback = structured.filter(line => !line.startsWith('|'));
        const excerpt = selected.length ? selected : fallback.length ? fallback : lines.filter(line => !line.startsWith('![') && !line.startsWith('|'));
        const steps = excerpt.slice(0, 3).map(line => {
            if (line.startsWith('|')) line = line.split('|').slice(2, -1).join(' ').trim();
            return line.replace(/^\d+\.\s*|^-\s+|\*\*|\x60/g, '');
        });
        return {title: section.title, steps, href: '/help?' + new URLSearchParams({topic: chapter.title, section: section.title})};
    }
}
