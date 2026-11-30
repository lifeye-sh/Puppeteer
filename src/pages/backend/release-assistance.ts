import type {DeploymentUnit, ProjectConfiguration} from '../../api/project-release-api';

export function releaseIntent(input: string): 'guide' | 'prepare' | null {
    const text = input.trim();
    const namesDestination = /发(?:到|往)\s*(?:Linux|Windows|K8s|Kubernetes|(?:开发|测试|预发|预发布|生产)环境)/i.test(text);
    if (!/(?:发布|部署|上线|发版)/.test(text) && !namesDestination) {
        const releaseTopic = /制品|部署单元|版本组合|固定计划|灰度流量|发布审批|项目.*(?:回滚|回退|晋级)/;
        const asks = /怎么|如何|怎样|流程|步骤|指导|失败|问题|[？?]/;
        return (asks.test(text) && releaseTopic.test(text)) || /^(?:小P[，,\s]*)?(?:怎么|如何|怎样)(?:回滚|回退)[？?。！!\s]*$/i.test(text) ? 'guide' : null;
    }
    if (/(?:发布会|发布者|新闻|文章|视频|微博|小红书|朋友圈|公众号|招聘|公告|帖子|npm\s*包)/i.test(text)) return null;
    if (/(?:申请访问|申请权限|帮我申请|帮我删除|帮我修改文件)/.test(text)) return null;
    const context = /跨平台|项目|应用|程序|服务|组件|版本|环境|主机|单元|制品|发布(?:计划|审批|记录)|回滚|回退|服务器|Linux|Windows|Docker|Compose|Kubernetes|K8s|部署|发版/i.test(text);
    const action = /^(?:小P[\s,，：:]*)?(?:请[\s，,]*)?(?:帮我|替我|协助我|带我|帮助我|我要|我想|我需要|准备|开始|发起)|^(?:发布|部署|上线)(?:项目|应用|到|至)/i.test(text);
    const namedRequest = /^(?:小P[，,\s]*)?(?:请)?(?:帮我|带我|替我|教我|如何|怎么)(?:发版|发布)(?:\s*[A-Z][A-Z0-9_.-]*|\s*[「“][^」”]+[」”])?[？?。！!\s]*$/i.test(text);
    if (!context && !namedRequest) return null;
    if (/(?:不要|别|无需|不用|暂缓|取消|停止)(?:直接|自动|帮我|替我|立刻|马上)?(?:发布|部署|上线|发版|发到|发往)/.test(text)) return null;
    if (/[?？]|如何|怎么|怎样|流程|步骤|注意事项|指南|教我|指导|介绍|解释|帮我了解|为什么|失败|报错|排查|能否|是否|可以吗|查(?:看|询).*(?:记录|状态|计划)|发布方案/.test(text)) return 'guide';
    if (action) return 'prepare';
    return /跨平台发布|项目发布|发布项目|发布计划|项目部署|部署项目/.test(text) ? 'guide' : null;
}

type Named = {id: string; name: string; slug?: string};

export function namedReleasePlan(text: string): string {
    const labels = [...text.matchAll(/计划标识\s*(?:设为|设置为|为|是)?\s*[:：=]?\s*/g)];
    if (labels.length !== 1) return '';
    const value = text.slice(labels[0].index! + labels[0][0].length);
    const token = /^["“「']?([A-Za-z0-9][A-Za-z0-9._-]{0,63})(?:["”」']?)(?=$|[\s，。；,;！!])/.exec(value);
    if (!token || /^\s*(?:或者|或|\/)/.test(value.slice(token[0].length))) return '';
    return token[1];
}

function mentions(text: string, value: string | undefined) {
    const name = value?.trim();
    if (!name) return false;
    const escaped = name.replace(/[.*+?^${}()|[\]\\]/g, '\\$&');
    const start = /^[a-z0-9_.-]/i.test(name) ? '(?<![a-z0-9_.-])' : '';
    const end = /[a-z0-9_.-]$/i.test(name) ? '(?![a-z0-9_.-])' : '';
    return new RegExp(start + escaped + end, 'i').test(text);
}

export function matchReleaseChoice<T extends Named>(text: string, choices: readonly T[]): T | undefined {
    if (/不要|排除|除了|跳过|别(?:发|用|选)/.test(text)) return undefined;
    const found = choices.filter(choice => mentions(text, choice.name) || mentions(text, choice.slug));
    return found.length === 1 ? found[0] : undefined;
}

type ReleaseEnvironment = Named & {tier?: string};

export function matchReleaseUnit(text: string, units: readonly DeploymentUnit[], environments: readonly ReleaseEnvironment[] = [], components: readonly Named[] = []): DeploymentUnit | undefined {
    if (/不要|排除|除了|跳过|别(?:发|用|选)/.test(text)) return undefined;
    if (/\b(?:mac\s?os|darwin|osx|android|ios|i[3-6]86|armv[6-8]l?|riscv64|ppc64le|x86(?![_-]64)|win32)\b|32\s*位/i.test(text)) return undefined;
    const platforms = [
        {field: 'targetOS', key: 'linux', match: /\blinux\b/i},
        {field: 'targetOS', key: 'windows', match: /\bwindows\b/i},
        {field: 'targetArch', key: 'amd64', match: /\b(?:amd64|x64|x86[_-]64)\b/i},
        {field: 'targetArch', key: 'arm64', match: /\b(?:arm64|aarch64)\b/i},
    ] as const;
    const filters = platforms.filter(platform => platform.match.test(text));
    const modes: {match: RegExp; options: string[]}[] = [
        {match: /systemd/i, options: ['systemd']},
        {match: /windows[\s-]*(?:service\b|服务(?!器))/i, options: ['windows-service']},
        {match: /windows[\s-]*(?:container|容器)|容器(?:部署)?到\s*windows/i, options: ['windows-container']},
        {match: /compose/i, options: ['docker-compose']},
        {match: /kubernetes|k8s/i, options: ['kubernetes']},
        {match: /IIS/i, options: ['iis-static', 'iis-aspnet', 'iis-proxy']},
        {match: /IIS.{0,8}反向代理/i, options: ['iis-proxy']},
        {match: /IIS.{0,8}静态/i, options: ['iis-static']},
        {match: /IIS.{0,8}ASP[.]?NET/i, options: ['iis-aspnet']},
        {match: /文件分发/, options: ['files']},
        {match: /托管任务|定时任务|一次性任务/, options: ['task']},
        {match: /交互桌面|桌面(?:分发|程序|应用)/, options: ['desktop']},
    ];
    const requestedModes = modes.filter(mode => mode.match.test(text));
    const tierTerms: Record<string, RegExp> = {
        development: /开发环境|\b(?:dev|development)\b/i,
        test: /测试环境|(?:在|到|至)测试|\b(?:test|testing|qa)\b/i,
        staging: /预发(?:布)?环境|(?:在|到|至)预发|\b(?:stage|staging|preprod)\b/i,
        production: /生产环境|(?:在|到|至)生产|\b(?:prod|production)\b/i,
    };
    const tiers = Object.keys(tierTerms).filter(tier => tierTerms[tier].test(text));
    if (tiers.length > 1) return undefined;
    const namedEnvironments = environments.filter(env => mentions(text, env.name) || mentions(text, env.slug));
    if (namedEnvironments.length > 1) return undefined;
    if (text.includes('环境') && !tiers.length && !namedEnvironments.length) return undefined;
    const namedComponents = components.filter(component => mentions(text, component.name) || mentions(text, component.slug));
    if (namedComponents.length > 1 || (text.includes('组件') && !namedComponents.length)) return undefined;
    const named = units.filter(unit => mentions(text, unit.name) || mentions(text, unit.slug));
    if (!named.length && !filters.length && !namedEnvironments.length && !tiers.length && !namedComponents.length && !requestedModes.length) return undefined;
    const candidates = (named.length ? named : units).filter(unit => {
        if (!filters.every(filter => unit[filter.field] === filter.key)) return false;
        if (!requestedModes.every(mode => mode.options.includes(unit.mode))) return false;
        if (namedComponents.length && namedComponents[0].id !== unit.componentId) return false;
        if (namedEnvironments.length && namedEnvironments[0].id !== unit.environmentId) return false;
        if (!tiers.length) return true;
        const environment = environments.find(env => env.id === unit.environmentId);
        return environment?.tier === tiers[0];
    });
    return candidates.length === 1 ? candidates[0] : undefined;
}

export function releaseStartPath(projectId: string, unit?: Pick<DeploymentUnit, 'id' | 'componentId' | 'environmentId'>, versionId?: string) {
    const params = new URLSearchParams({view: 'releases', start: '1'});
    if (unit) {
        params.set('component', unit.componentId);
        params.set('environment', unit.environmentId);
        params.set('unit', unit.id);
    }
    if (versionId) params.set('version', versionId);
    return '/projects/' + encodeURIComponent(projectId) + '?' + params.toString();
}

export function releasePlatformNotes(unit: Pick<DeploymentUnit, 'targetOS' | 'targetArch' | 'mode'>) {
    const notes: Record<string, string> = {
        files: '核对制品摘要、发布目录及目标机的写入权限。',
        systemd: '核对 systemd 服务账号、入口的执行权限及健康检查端口。',
        'windows-service': '确认使用原生服务或控制台包装器，核对服务账户、入口和目标机 Agent。',
        'iis-static': '核对 IIS 站点、物理路径、绑定及证书。',
        'iis-aspnet': '核对 IIS 应用池、托管运行时、站点绑定及证书。',
        'iis-proxy': '核对 IIS 站点、反向代理模块和后端监听端口。',
        'docker-compose': '核对 ZIP 中的 compose-release.json、目标机上的镜像及端口映射。',
        'windows-container': '核对 Windows 主机与镜像的系统版本、架构和隔离方式。',
        kubernetes: '核对集群、命名空间、Deployment、镜像摘要及节点平台。',
        desktop: '核对目标用户会话、应用入口和安装回执，再决定是否分发下一批。',
        task: '核对任务入口、执行账户、触发条件和结果归档位置。',
    };
    return unit.targetOS + ' / ' + unit.targetArch + '。' + (notes[unit.mode] ?? '核对所选运行方式的制品、目标和预检结果。');
}

type ReleaseStep = {view: string; label: string; detail: string; params: Record<string, string>};

export function releaseNextStep(configuration: ProjectConfiguration, accountId: string, unitId?: string): ReleaseStep {
    const {project, components, environments, units} = configuration;
    const inspect = (detail: string): ReleaseStep => ({view: 'releases', label: '查看发布计划', detail, params: {}});
    if (project.archived) return inspect('项目已归档，可查阅已有计划和发布记录。需要继续发布时，请项目所有者先恢复项目。');
    if (project.accessRole === 'viewer') return inspect('你可以查看发布计划。准备新的计划需要项目维护者或所有者协助。');
    const editable = environments.filter(env => project.accessRole === 'owner' || !env.policy || env.policy.configure.includes(accountId));
    if (environments.length && !editable.length) return inspect('当前账户没有可配置的发布环境。请项目所有者核对环境权限。');
    if (!components.length) return {view: 'components', label: '准备应用组件', detail: '先登记要发布的应用及技术栈。前端和服务端可分别建立组件。', params: {}};
    if (!environments.length) return {view: 'environments', label: '准备部署环境', detail: '建立测试、预发布或生产环境，并核对对应的审批要求。', params: {}};
    if (!units.length) return {view: 'units', label: '准备部署单元', detail: '将组件关联到环境，按目标系统、架构和运行方式分别建立部署单元。', params: {}};
    const unit = units.find(item => item.id === unitId);
    if (!unit) return {view: 'releases', label: '选择部署单元', detail: '选择本次发布的组件、环境和目标单元。每种平台分别核对制品及目标。', params: {start: '1'}};
    if (!editable.some(env => env.id === unit.environmentId)) return inspect('当前账户不能为所选单元配置发布环境。可联系项目所有者核对权限，或选择其他单元。');
    if (!unit.artifactId) return {view: 'unit-artifact', label: '选择单元制品', detail: '为此单元选择与组件、系统和架构匹配的制品。尚无可用制品时，可在项目制品中上传 ZIP 或从构建来源导入。', params: {unitId: unit.id}};
    if (unit.mode !== 'files' && !unit.runtimeConfigured) return {view: 'runtime', label: '补充运行配置', detail: releasePlatformNotes(unit), params: {unitId: unit.id}};
    return {view: 'releases', label: '核对发布目标与版本', detail: '核对目标资产、版本组合和制品摘要，再预览固定计划。执行前还需完成预检及环境要求的审批。', params: {start: '1'}};
}
