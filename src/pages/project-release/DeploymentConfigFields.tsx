import {Button, Checkbox, Descriptions, Form, Input, InputNumber, Select, Space, Typography} from 'antd';
import type {DeploymentConfig, DeploymentUnit, RuntimeConfig} from '@/api/project-release-api';
import ComposeConfigFields, {defaultComposeService} from './ComposeConfigFields';

export const deploymentModes = ['files', 'systemd', 'windows-service', 'iis-static', 'iis-aspnet', 'iis-proxy', 'docker-compose'];
const nameRules = [{required: true, pattern: /^[a-z][a-z0-9-]{0,62}$/, message: '以小写字母开头，最多 63 位小写字母、数字或连字符'}];
const field = (name: string) => ['deployment', name];
const groupField = (group: string, name: string) => ['deployment', group, name];
const choices = (values: string[]) => values.map(value => ({value, label: value}));

export function defaultDeployment(unit: DeploymentUnit): DeploymentConfig {
    const base: DeploymentConfig = {directory: '', retainVersions: 3};
    if (unit.mode === 'docker-compose') base.compose = {services: [defaultComposeService(unit.slug)]};
    if (unit.mode === 'systemd') base.systemd = {name: unit.slug, user: '', group: '', restart: 'on-failure', enabled: true};
    if (unit.mode === 'windows-service') base.windowsService = {name: unit.slug, displayName: 'Next Terminal '+unit.slug, hosting:'wrapper', maxProcesses:16, startMode: 'manual', account: 'LocalService'};
    if (unit.mode.startsWith('iis-')) base.iis = {...(unit.mode === 'iis-proxy' ? {upstreamPort: 3000} : {}), siteName: unit.slug, applicationPool: unit.slug, managedRuntimeVersion: 'none', pipelineMode: 'Integrated', bindings: [{protocol: 'http', ipAddress: '*', port: 8080, hostname: '', certificateThumbprint: '', sni: false}]};
    return base;
}

// Remove fields retained by the form when a binding changes from HTTPS to HTTP.
export function cleanDeployment(input: DeploymentConfig): DeploymentConfig {
    return {...input, ...(input.compose ? {compose: {services: input.compose.services.map(service => ({...service, command: service.command ?? [], ports: service.ports ?? []}))}} : {}),
        ...(input.systemd ? {systemd: {...input.systemd, group: input.systemd.group ?? '', enabled: !!input.systemd.enabled}} : {}),
        ...(input.windowsService ? {windowsService: {...input.windowsService, maxProcesses: input.windowsService.hosting === 'wrapper' ? input.windowsService.maxProcesses : undefined}} : {}),
        ...(input.iis ? {iis: {...input.iis, bindings: input.iis.bindings.map(b => ({...b, hostname: b.hostname ?? '',
            certificateThumbprint: b.protocol === 'https' ? b.certificateThumbprint ?? '' : '', sni: b.protocol === 'https' && !!b.sni}))}} : {})};
}

export function DeploymentSummary({config}: {config?: DeploymentConfig}) {
    if (!config) return <Typography.Paragraph type="secondary">尚未定义发布目录及专用配置，部署预检将阻断。</Typography.Paragraph>;
    return <Descriptions column={1} bordered size="small" items={[
        {key: 'root', label: '发布根目录', children: config.directory},
        {key: 'retention', label: '目标保留版本数', children: config.retainVersions},
        ...(config.compose ? [{key:'composeManifest', label:'制品清单', children:<Button onClick={() => {
            const url = URL.createObjectURL(new Blob([JSON.stringify(config.compose, null, 2)], {type:'application/json'}));
            const link = document.createElement('a');
            link.href = url;
            link.download = 'compose-release.json';
            link.click();
            window.setTimeout(() => URL.revokeObjectURL(url), 1000);
        }}>下载 compose-release.json</Button>}, {key: 'compose', label: '容器服务', children: <ul>{config.compose.services.map(service => <li key={service.name} style={{overflowWrap: 'anywhere'}}>{service.name} · {service.image} · UID/GID {service.uid}:{service.gid} · {service.memoryMiB} MiB · CPU {service.cpuPercent}%{service.ports?.map(port => <div key={port.hostIP + ':' + port.published + '/' + port.protocol}>{port.hostIP}:{port.published} → {port.target}/{port.protocol}</div>)}</li>)}</ul>}] : []),
        ...(config.systemd ? [
            {key: 'service', label: 'systemd 服务', children: `${config.systemd.name}.service`},
            {key: 'user', label: '运行账户', children: `${config.systemd.user}${config.systemd.group ? ` : ${config.systemd.group}` : ''}`},
            {key: 'restart', label: '启动与恢复', children: `${config.systemd.enabled ? '开机启动' : '手动启动'} · Restart=${config.systemd.restart}`},
            {key: 'data', label: '应用数据', children: config.systemd.persistentData ? '独立持久化目录（STATE_DIRECTORY）' : '未启用'},
        ] : []),
        ...(config.windowsService ? [
            {key: 'hosting', label: '托管方式', children: config.windowsService.hosting === 'wrapper' ? `包装器托管 · 最多 ${config.windowsService.maxProcesses} 个进程` : '原生 Windows 服务'},
            {key: 'service', label: 'Windows 服务', children: `${config.windowsService.name} · ${config.windowsService.displayName}`},
            {key: 'identity', label: '身份与启动', children: `${config.windowsService.account} · ${config.windowsService.startMode}`},
        ] : []),
        ...(config.iis ? [
            {key: 'site', label: 'IIS 站点 / 应用池', children: `${config.iis.siteName} / ${config.iis.applicationPool}`},
            ...(config.iis.upstreamPort ? [{key: 'upstream', label: 'HTTP 上游', children: `127.0.0.1:${config.iis.upstreamPort}`}] : []),
            {key: 'pool', label: 'CLR / 管道', children: `${config.iis.managedRuntimeVersion} / ${config.iis.pipelineMode}`},
            {key: 'bindings', label: '绑定', children: <ul>{config.iis.bindings.map((b, i) => <li key={i} style={{overflowWrap: 'anywhere'}}>{b.protocol} · {b.ipAddress}:{b.port} · {b.hostname || '无主机名'}{b.protocol === 'https' ? ` · SNI ${b.sni ? '开启' : '关闭'} · 证书 ${b.certificateThumbprint}` : ''}</li>)}</ul>},
        ] : []),
    ]}/>;
}

export default function DeploymentConfigFields({unit, disabled}: {unit: DeploymentUnit; disabled: boolean}) {
    return <>
        {unit.mode === 'docker-compose' && <ComposeConfigFields disabled={disabled}/>}
        <Form.Item name={field('directory')} label="发布根目录" extra="填写专用的绝对路径，不使用磁盘根目录。系统仍需核验该目录归属和权限。" rules={[{required: true, whitespace: true}]}><Input placeholder={unit.targetOS === 'windows' ? 'D:\\apps\\orders' : '/opt/apps/orders'}/></Form.Item>
        <Form.Item name={field('retainVersions')} label="目标保留版本数" extra="1–20 个；这是保留策略定义，历史发布或正在使用的版本仍需保护。" rules={[{required: true}]}><InputNumber min={1} max={20} precision={0}/></Form.Item>
        {unit.mode === 'systemd' && <>
            <Form.Item name={groupField('systemd', 'name')} label="服务名称（不含 .service）" rules={nameRules}><Input/></Form.Item>
            <Space align="start" wrap>
                <Form.Item name={groupField('systemd', 'user')} label="已有系统用户" rules={[{required: true, pattern: /^[a-z_][a-z0-9_-]{0,31}$/}]}><Input/></Form.Item>
                <Form.Item name={groupField('systemd', 'group')} label="已有系统组（可选）" rules={[{pattern: /^[a-z_][a-z0-9_-]{0,31}$/}]}><Input/></Form.Item>
            </Space>
            <Form.Item name={groupField('systemd', 'restart')} label="异常恢复策略" rules={[{required: true}]}><Select options={[{value: 'no', label: '不自动重启'}, {value: 'on-failure', label: '失败时重启'}, {value: 'always', label: '退出后重启'}]}/></Form.Item>
            <Form.Item name={groupField('systemd', 'enabled')} valuePropName="checked"><Checkbox>随系统启动</Checkbox></Form.Item>
            <Form.Item name={groupField('systemd', 'persistentData')} valuePropName="checked" extra="应用通过 STATE_DIRECTORY 获取可写目录；升级、回退及版本清理保留数据。需要 systemd 244 或更新版本。"><Checkbox>启用应用数据持久化</Checkbox></Form.Item>
        </>}
        {unit.mode === 'windows-service' && <>
            <Form.Item name={groupField('windowsService', 'hosting')} label="托管方式" extra="未设置的旧配置按原生服务处理，不会自动转换。"><Select placeholder="原生 Windows 服务" options={[{value: 'native', label: '原生 Windows 服务（实现 SCM 协议）'}, {value: 'wrapper', label: '包装器托管（控制台 / Node.js / Python / Go）'}]}/></Form.Item>
            <Form.Item noStyle shouldUpdate={(a: RuntimeConfig, b: RuntimeConfig) => a.deployment?.windowsService?.hosting !== b.deployment?.windowsService?.hosting}>
                {({getFieldValue}) => getFieldValue(['deployment', 'windowsService', 'hosting']) === 'wrapper' && <>
                    <Form.Item name={groupField('windowsService', 'maxProcesses')} label="进程树数量上限" rules={[{required: true}]} initialValue={16}><InputNumber min={1} max={128} precision={0}/></Form.Item>
                    <Typography.Paragraph type="secondary">入口 .exe 和工作目录必须位于发布根目录内；解释器随制品提供。账号选择 LocalService 或 NetworkService。可使用包装器模板生成与当前执行器匹配的服务名称、启动方式和超时。</Typography.Paragraph>
                </>}
            </Form.Item>
            <Form.Item name={groupField('windowsService', 'name')} label="服务名称" rules={nameRules}><Input/></Form.Item>
            <Form.Item name={groupField('windowsService', 'displayName')} label="显示名称" rules={[{required: true, whitespace: true, max: 120}]}><Input/></Form.Item>
            <Form.Item name={groupField('windowsService', 'account')} label="内置运行账户" rules={[{required: true}]}><Select options={choices(['LocalService', 'NetworkService'])}/></Form.Item>
            <Form.Item name={groupField('windowsService', 'startMode')} label="启动方式" rules={[{required: true}]}><Select options={[{value: 'manual', label: '手动'}]}/></Form.Item>
            <Typography.Paragraph type="secondary">保存服务定义不会将普通控制台程序转换为原生 Windows 服务；非原生服务程序还需要匹配的服务包装器。</Typography.Paragraph>
        </>}
        {unit.mode.startsWith('iis-') && <>
            {unit.mode === 'iis-proxy' && <Form.Item name={groupField('iis', 'upstreamPort')} label="后端服务的本机 HTTP 端口" extra="填写 Node.js、Python 或 Go 服务在 127.0.0.1 上监听的端口，与站点绑定端口分开。" rules={[{required: true}]}><InputNumber min={1024} max={65535} precision={0}/></Form.Item>}
            <Form.Item name={groupField('iis', 'siteName')} label="站点名称" rules={nameRules}><Input/></Form.Item>
            <Form.Item name={groupField('iis', 'applicationPool')} label="专用应用池名称" rules={nameRules}><Input/></Form.Item>
            <Form.Item name={groupField('iis', 'managedRuntimeVersion')} label="应用池 CLR" rules={[{required: true}]}><Select options={[{value: 'none', label: '无托管代码（静态 / ASP.NET Core）'}, ...(unit.mode === 'iis-aspnet' ? [{value: 'v4.0', label: 'v4.0（ASP.NET Framework）'}] : [])]}/></Form.Item>
            <Form.Item name={groupField('iis', 'pipelineMode')} label="管道模式" dependencies={[groupField('iis', 'managedRuntimeVersion')]} rules={[{required: true}, ({getFieldValue}) => ({validator: (_, value) => getFieldValue(groupField('iis', 'managedRuntimeVersion')) !== 'none' || value === 'Integrated' ? Promise.resolve() : Promise.reject(new Error('无托管代码请选择 Integrated'))})]}><Select options={choices(['Integrated', 'Classic'])}/></Form.Item>
            <Typography.Paragraph type="secondary">HTTPS 引用目标机器 LocalMachine/My 中的已有证书。证书存在性、有效期和私钥权限将在目标环境核验。</Typography.Paragraph>
            <Form.List name={groupField('iis', 'bindings')}>{(fields, {add, remove}) => <>
                {fields.map((f, index) => <div key={f.key} style={{border: '1px solid #ddd', padding: 12, marginBottom: 12}}>
                    <div style={{marginBottom: 12}}><Typography.Text strong>绑定 {index + 1}</Typography.Text></div>
                    <Space align="start" wrap>
                        <Form.Item name={[f.name, 'protocol']} label="协议" rules={[{required: true}]}><Select style={{width: 110}} options={choices(['http', 'https'])}/></Form.Item>
                        <Form.Item name={[f.name, 'ipAddress']} label="IP 地址（* 表示所有）" rules={[{required: true}]}><Input/></Form.Item>
                        <Form.Item name={[f.name, 'port']} label="端口" rules={[{required: true}]}><InputNumber min={1} max={65535} precision={0}/></Form.Item>
                    </Space>
                    <Form.Item name={[f.name, 'hostname']} label="主机名（可选，不含协议或端口）" normalize={(v: string) => v.toLowerCase()}><Input placeholder="app.example.com"/></Form.Item>
                    <Form.Item noStyle shouldUpdate={(a: RuntimeConfig, b: RuntimeConfig) => a.deployment?.iis?.bindings?.[f.name]?.protocol !== b.deployment?.iis?.bindings?.[f.name]?.protocol}>
                        {({getFieldValue}) => getFieldValue(['deployment', 'iis', 'bindings', f.name, 'protocol']) === 'https' && <>
                            <Form.Item name={[f.name, 'certificateThumbprint']} label="证书指纹（40 位十六进制）" normalize={(v: string) => v.toUpperCase()} rules={[{required: true, pattern: /^[0-9A-F]{40}$/}]}><Input/></Form.Item>
                            <Form.Item name={[f.name, 'sni']} valuePropName="checked"><Checkbox>启用 SNI（需要 DNS 主机名）</Checkbox></Form.Item>
                        </>}
                    </Form.Item>
                    <Button disabled={disabled || fields.length <= 1} onClick={() => remove(f.name)}>移除绑定</Button>
                </div>)}
                <Button disabled={disabled || fields.length >= 16} onClick={() => add({protocol: 'http', ipAddress: '*', port: 8080, hostname: '', certificateThumbprint: '', sni: false})} style={{marginBottom: 16}}>添加绑定（最多 16 项）</Button>
            </>}</Form.List>
        </>}
    </>;
}
