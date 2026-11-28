import ProjectWorkspacePanel from './ProjectWorkspacePanel';
import {useEffect, useState} from 'react';
import {useQuery, useQueryClient} from '@tanstack/react-query';
import {Alert, Button, Checkbox, Descriptions, Form, Input, InputNumber, Popconfirm, Select, Space, Spin, Typography} from 'antd';
import {useBackendRuntime} from '@/hook/BackendRuntimeContext';
import {projectReleaseApi, type DeploymentUnit, type HealthConfig, type UnitRuntime} from '@/api/project-release-api';
import DeploymentConfigFields, {cleanDeployment, defaultDeployment, deploymentModes, DeploymentSummary} from './DeploymentConfigFields';
import RuntimeTemplatePanel from './RuntimeTemplatePanel';
import TemplateVersionPanel from './TemplateVersionPanel';
import TaskResultFields, {TaskResultSummary} from './TaskResultFields';
import TaskScheduleFields, {scheduleFromForm, TaskScheduleSummary, type RuntimeFormValues} from './TaskScheduleFields';
import ProjectAIDraftPanel from './ProjectAIDraftPanel';

const noHealth: HealthConfig = {kind: 'none', port: 0, path: '', tls: false, expectedStatus: 0, timeoutSeconds: 0, intervalSeconds: 0, attempts: 0};
const bytes = (max: number) => ({validator: (_: unknown, value: string) => new TextEncoder().encode(value ?? '').length <= max ? Promise.resolve() : Promise.reject(new Error(`不能超过 ${max} 字节`))});
export default function UnitRuntimePanel({projectId, unit, onClose}: {projectId: string; unit: DeploymentUnit; onClose: () => void}) {
    const {account, capabilities} = useBackendRuntime();
    const proxyAvailable = capabilities.features['projects.iis-proxy']?.state === 'available';
    const deploymentAvailable = deploymentModes.includes(unit.mode) && (unit.mode !== 'iis-proxy' || proxyAvailable);
    const canDefineTaskResult = unit.mode === 'task' && capabilities.features['projects.task-results']?.state === 'available';
    const canDefineSchedule = unit.mode === 'task' && capabilities.features['projects.task-schedules']?.state === 'available';
    const client = useQueryClient();
    const key = ['project-release-runtime', account.id, projectId, unit.id];
    const query = useQuery({queryKey: key, queryFn: () => projectReleaseApi.runtime(projectId, unit.id), retry: false, refetchInterval: 15000});
    const [editing, setEditing] = useState<UnitRuntime>();
    const [clearVersion, setClearVersion] = useState<number>();
    const [form] = Form.useForm<RuntimeFormValues>();
    const [busy, setBusy] = useState(false);
    const [taskResultEnabled, setTaskResultEnabled] = useState(false);
    const [deploymentEnabled, setDeploymentEnabled] = useState(false);
    const editingProxySite = editing?.unit.mode === 'iis-proxy' && deploymentAvailable && deploymentEnabled;
    const [error, setError] = useState('');
    const kind = Form.useWatch(['health', 'kind'], form);
    useEffect(() => {
        if (!editing) return;
        form.resetFields();
        form.setFieldsValue(editing.config ?? {process: editing.processAllowed ? {executable: '', arguments: [], workingDirectory: '', startTimeoutSeconds: editing.unit.mode === 'windows-service' ? 30 : 60, stopTimeoutSeconds: editing.unit.mode === 'windows-service' ? 10 : 30, runTimeoutSeconds: editing.unit.mode === 'task' ? 3600 : 0} : null, health: {...noHealth}});
        setTaskResultEnabled(!!editing.config?.taskResult);
        const schedule = editing.config?.taskSchedule;
        form.setFieldsValue({
            scheduleOwner: schedule?.owner ?? 'manual',
            platformSchedule: schedule?.owner === 'platform' ? {cron: schedule.cron, timezone: schedule.timezone, misfire: schedule.misfire}
                : {cron: '', timezone: 'Asia/Shanghai', misfire: 'skip'},
        });
        setDeploymentEnabled(!!editing.config?.deployment);
        if (!editing.config?.deployment && deploymentAvailable) form.setFieldValue('deployment', defaultDeployment(editing.unit));
    }, [editing, form, deploymentAvailable]);
    const readOnly = !query.data?.canEdit || !!query.error;
    const refresh = () => Promise.all([
        client.invalidateQueries({queryKey: key}),
        client.invalidateQueries({queryKey: ['project-release-configuration', account.id, projectId]}),
        client.invalidateQueries({queryKey: ['project-release-projects', account.id]}),
        client.invalidateQueries({queryKey: ['project-release-targets', account.id, projectId, unit.id]}),
        client.invalidateQueries({queryKey: ['project-release-plans', account.id, projectId]}),
    ]);
    const cancel = () => {setEditing(undefined); form.resetFields();};
    const mutate = async (operation: () => Promise<unknown>) => {
        setBusy(true); setError('');
        try {await operation(); cancel();} catch (cause) {setError((cause as Error).message);}
        finally {await refresh(); setBusy(false);}
    };
    const edit = () => {
        if (!query.data || readOnly) return;
        const data = query.data;
        setError('');
        setEditing(data);
    };
    const data = query.data;
    const config = data?.config;
    if (unit.mode === 'kubernetes' || unit.mode === 'windows-container') {
        const kubernetes = unit.mode === 'kubernetes';
        return <ProjectWorkspacePanel title={`${unit.name} · 运行配置`} open size={900} onClose={onClose}>
            <Alert type="info" showIcon title={kubernetes ? '运行配置由集群内的 Deployment 管理' : '运行配置随 Windows 容器制品发布'}
                description={kubernetes
                    ? '在集群中配置启动参数、环境变量和就绪探针。在制品 ZIP 根目录放入 kubernetes-release.json，填写每个目标的集群、命名空间、Deployment、容器和镜像摘要。'
                    : '在制品 ZIP 根目录放入 windows-container.json，填写镜像摘要和部署所需的端口、公开配置及数据卷。健康检查使用镜像内的 HEALTHCHECK。'}/>
            <Typography.Paragraph>将制品关联到此部署单元并创建发布计划后，可以在计划详情中发布、观察和恢复。</Typography.Paragraph>
            {(query.error || error) && <Alert type="error" title={query.error?.message || error}/>}
            {data && config && <Popconfirm title="清除旧运行配置以使用制品清单？" onOpenChange={open => {if (open) setClearVersion(data.unit.version);}}
                onConfirm={() => !readOnly && clearVersion !== undefined && mutate(() => projectReleaseApi.clearRuntime(projectId, unit.id, clearVersion))}>
                <Button disabled={readOnly || busy}>清除旧运行配置</Button>
            </Popconfirm>}
        </ProjectWorkspacePanel>;
    }
    return <ProjectWorkspacePanel title={`${unit.name} · 运行配置`} open size={900} onClose={() => {if (!busy) {cancel(); onClose();}}} closable={!busy} maskClosable={!busy}>
        <Alert type="info" showIcon title="保存发布目录、运行参数和健康检查定义，不会立即部署或修改资产。"/>
        <div style={{marginBlock: 12}}><RuntimeTemplatePanel projectId={projectId} unit={unit} disabled={busy || readOnly} onUse={preview => {
            if (!data || preview.unitVersion !== data.unit.version) {setError('部署单元已变化，请刷新后重新生成模板。'); void refresh(); return;}
            setError(''); setEditing({...data, config: {...preview.config, taskSchedule: preview.config.taskSchedule ?? data.config?.taskSchedule}});
        }}/><ProjectAIDraftPanel unitId={unit.id} disabled={busy || readOnly}/></div>
        <Typography.Paragraph type="secondary" style={{marginTop: 12}}>配置对项目成员可见，请勿在命令参数中填写密码或令牌；敏感配置请使用环境密钥引用。程序与参数分别保存，不自动拼接或展开命令。</Typography.Paragraph>
        {error && <Alert type="error" title={error} style={{marginBottom: 12}}/>}
        {query.isPending ? <Spin/> : query.error || !data ? <Alert type="error" title={query.error?.message ?? '无法读取运行配置'}/> : <>
            <Typography.Paragraph>目标：{data.unit.targetOS} / {data.unit.targetArch} · {data.unit.mode}</Typography.Paragraph>
            <Space style={{marginBottom: 16}}>
                <TemplateVersionPanel project={projectId} unit={unit.id} version={data.unit.version} disabled={readOnly || busy || !!editing} onApply={refresh}/>
                <Button type="primary" disabled={readOnly || busy || !!editing || config?.deployment?.systemd?.environmentOnly || !!config?.deployment?.windowsService?.runtimeConsumerUnit} onClick={edit}>{config ? '编辑运行配置' : '配置运行参数'}</Button>
                <Button loading={query.isFetching} onClick={() => void refresh()}>刷新运行配置</Button>
                {config && <Popconfirm title="清除运行配置？" description="仅清除定义，不会停止远端应用。" onOpenChange={open => {if (open) setClearVersion(data.unit.version);}}
                    onConfirm={() => !readOnly && clearVersion !== undefined && mutate(() => projectReleaseApi.clearRuntime(projectId, unit.id, clearVersion))}>
                    <Button danger disabled={readOnly || busy || !!editing}>清除运行配置</Button>
                </Popconfirm>}
            </Space>
            {!editing && (config ? <>
                {config.reviewedTemplate && <Typography.Paragraph>已审查方案 v{config.reviewedTemplate.revision} · <Typography.Text copyable>{config.reviewedTemplate.sha256}</Typography.Text></Typography.Paragraph>}
                <Typography.Title level={5}>发布目录与专用配置</Typography.Title>
                <DeploymentSummary config={config.deployment}/>
                {proxyAvailable && unit.mode === 'iis-proxy' && !!config.deployment?.iis?.upstreamPort && <Button href={projectReleaseApi.iisProxyPackageUrl(projectId, unit.id)} download="iis-proxy.zip">下载站点配置制品</Button>}
                {config.process && <Descriptions bordered column={1} size="small" items={[
                    {key: 'executable', label: '启动程序', children: config.process.executable},
                    {key: 'working', label: '工作目录', children: config.process.workingDirectory},
                    {key: 'arguments', label: '有序参数', children: config.process.arguments.length ? <ol>{config.process.arguments.map((value, i) => <li key={i}><Typography.Text code>{value === '' ? '（空字符串）' : value}</Typography.Text></li>)}</ol> : '无'},
                    {key: 'timeout', label: '超时（秒）', children: `启动 ${config.process.startTimeoutSeconds} / 停止 ${config.process.stopTimeoutSeconds}${data.unit.mode === 'task' ? ` / 运行 ${config.process.runTimeoutSeconds}` : ''}`},
                ]}/>}
                {config.taskResult && <TaskResultSummary contract={config.taskResult}/>}
                {canDefineSchedule && <TaskScheduleSummary schedule={config.taskSchedule} next={data.taskScheduleNext}/>}
                <Typography.Title level={5}>健康检查</Typography.Title>
                <Typography.Paragraph>{config.health.kind === 'none' ? '未配置；不代表应用已健康。' : `目标机本地 ${config.health.kind.toUpperCase()} 端口 ${config.health.port}，单次超时 ${config.health.timeoutSeconds} 秒，间隔 ${config.health.intervalSeconds} 秒，最多 ${config.health.attempts} 次。`}</Typography.Paragraph>
                {config.health.kind === 'http' && <Typography.Paragraph>{config.health.tls ? 'HTTPS' : 'HTTP'} GET {config.health.path} · 期望状态 {config.health.expectedStatus} · 不跟随重定向</Typography.Paragraph>}
            </> : <Typography.Paragraph type="secondary">尚未配置运行参数。</Typography.Paragraph>)}
            {editing && <Form form={form} layout="vertical" disabled={busy || readOnly} onValuesChange={changed => {
                if (changed.health?.kind && changed.health.kind !== 'none') {
                    const current = form.getFieldValue('health') as HealthConfig;
                    form.setFieldsValue({health: {...current, port: current.port || 8080, path: current.path || '/health', expectedStatus: current.expectedStatus || 200, timeoutSeconds: current.timeoutSeconds || 5, intervalSeconds: current.intervalSeconds || 10, attempts: current.attempts || 6}});
                }
            }} onFinish={values => {
                if (readOnly) return;
                const health: HealthConfig = values.health.kind === 'none' ? {...noHealth} : values.health.kind === 'tcp' ? {...values.health, path: '', tls: false, expectedStatus: 0} : {...values.health, tls: !!values.health.tls};
                const process = !editingProxySite && editing.processAllowed && values.process ? {...values.process, arguments: values.process.arguments ?? [], runTimeoutSeconds: editing.unit.mode === 'task' ? values.process.runTimeoutSeconds : 0} : null;
                const deployment = deploymentEnabled && values.deployment ? cleanDeployment(values.deployment) : undefined;
                const taskResult = canDefineTaskResult ? (taskResultEnabled ? values.taskResult : undefined) : editing.config?.taskResult;
                const taskSchedule = canDefineSchedule ? scheduleFromForm(values) : editing.config?.taskSchedule;
                void mutate(() => projectReleaseApi.saveRuntime(projectId, unit.id, {process, health, deployment, taskResult, taskSchedule}, editing.unit.version,
                    canDefineTaskResult && editing.config?.taskResult && !taskResultEnabled ? true : undefined,
                    canDefineSchedule && editing.config?.taskSchedule && !taskSchedule ? true : undefined));
            }}>
                {editingProxySite && editing.config?.process && <Alert type="info" showIcon title="保存站点配置会移除旧草稿中的进程定义。请在独立的后端服务单元中管理该程序。"/>}
                {editing.processAllowed && !editingProxySite ? <>
                    <Typography.Title level={5}>启动程序</Typography.Title>
                    <Form.Item name={['process', 'executable']} label="可执行文件绝对路径" extra={editing.unit.targetOS === 'windows' ? 'Windows 服务入口须位于该单元登记的发布根目录内。包装器示例 D:\\apps\\orders\\runtime\\node.exe；原生服务填写实现 SCM 的 .exe。' : '例如 /usr/bin/node 或 /opt/app/app。脚本请显式指定解释器。'} rules={[{required: true, whitespace: true}, bytes(2048)]}><Input/></Form.Item>
                    <Form.Item name={['process', 'workingDirectory']} label="工作目录绝对路径" rules={[{required: true, whitespace: true}, bytes(2048)]}><Input/></Form.Item>
                    <Form.List name={['process', 'arguments']}>{(fields, {add, remove}) => <>
                        <Typography.Paragraph>有序参数（最多 64 项，每项最多 2048 字节，总计最多 64 KiB）</Typography.Paragraph>
                        {fields.map((field, index) => <Space key={field.key} align="baseline" style={{display: 'flex'}}>
                            <Form.Item name={field.name} rules={[bytes(2048)]} style={{flex: 1}}><Input aria-label={`参数 ${index + 1}`} placeholder="一个输入框对应一个参数；允许空字符串"/></Form.Item>
                            <Button disabled={busy || readOnly} onClick={() => remove(field.name)}>移除参数</Button>
                        </Space>)}
                        <Button disabled={busy || readOnly || fields.length >= 64} onClick={() => add('')} style={{marginBottom: 16}}>添加参数</Button>
                    </>}</Form.List>
                    <Space align="start" wrap>
                        <Form.Item name={['process', 'startTimeoutSeconds']} label="启动超时（秒）" rules={[{required: true}]}><InputNumber min={1} max={3600} precision={0}/></Form.Item>
                        <Form.Item name={['process', 'stopTimeoutSeconds']} label="停止超时（秒）" rules={[{required: true}]}><InputNumber min={1} max={600} precision={0}/></Form.Item>
                        {editing.unit.mode === 'task' && <Form.Item name={['process', 'runTimeoutSeconds']} label="运行超时（秒）" rules={[{required: true}]}><InputNumber min={1} max={86400} precision={0}/></Form.Item>}
                    </Space>
                </> : <Alert type="info" title="此运行方式不使用独立进程启动参数。" style={{marginBottom: 16}}/>}
                {canDefineTaskResult && <>
                    <Checkbox checked={taskResultEnabled} disabled={busy || readOnly} onChange={e => {
                        if (e.target.checked && !form.getFieldValue('taskResult')) form.setFieldValue('taskResult', {successExitCodes: [0], requiredFiles: []});
                        setTaskResultEnabled(e.target.checked);
                    }}>定义任务成功条件</Checkbox>
                    {taskResultEnabled && <TaskResultFields windows={unit.targetOS === 'windows'} disabled={busy || readOnly}/>}
                </>}
                {canDefineSchedule && <TaskScheduleFields project={projectId} unit={unit.id} form={form}/>}
                <Typography.Title level={5}>发布目录与专用配置</Typography.Title>
                {deploymentAvailable ? <>
                    <Checkbox checked={deploymentEnabled} onChange={e => setDeploymentEnabled(e.target.checked)} style={{marginBottom: 16}}>定义发布目录及对应服务 / 站点配置</Checkbox>
                    {deploymentEnabled ? <DeploymentConfigFields unit={editing.unit} disabled={busy || readOnly}/> : <Typography.Paragraph type="secondary">可以先保存基础运行参数；缺少发布定义时，部署预检将阻断。</Typography.Paragraph>}
                </> : <Typography.Paragraph type="secondary">此运行方式的专用发布配置尚未开放。</Typography.Paragraph>}
                <Form.Item name={['health', 'kind']} label="健康检查类型" rules={[{required: true}]}><Select options={[{value: 'none', label: '不检查'}, ...(editing.healthAllowed ? [{value: 'tcp', label: 'TCP 端口'}, {value: 'http', label: 'HTTP / HTTPS'}] : [])]}/></Form.Item>
                {kind !== 'none' && <>
                    <Typography.Paragraph type="secondary">由未来执行器在目标机本地检查，不支持任意外部地址。HTTP 使用 GET、不跟随重定向，HTTPS 必须验证证书。</Typography.Paragraph>
                    <Form.Item name={['health', 'port']} label="目标机本地端口" rules={[{required: true}]}><InputNumber min={1} max={65535} precision={0}/></Form.Item>
                    {kind === 'http' && <>
                        <Form.Item name={['health', 'path']} label="检查路径" extra="例如 /health；不含主机、查询参数或片段。" rules={[{required: true}, bytes(2048)]}><Input/></Form.Item>
                        <Form.Item name={['health', 'tls']} valuePropName="checked"><Checkbox>使用 HTTPS</Checkbox></Form.Item>
                        <Form.Item name={['health', 'expectedStatus']} label="期望 HTTP 状态码" rules={[{required: true}]}><InputNumber min={200} max={399} precision={0}/></Form.Item>
                    </>}
                    <Space align="start" wrap>
                        <Form.Item name={['health', 'timeoutSeconds']} label="单次超时（秒）" rules={[{required: true}]}><InputNumber min={1} max={60} precision={0}/></Form.Item>
                        <Form.Item name={['health', 'intervalSeconds']} label="间隔（秒，至少为单次超时）" dependencies={[[ 'health', 'timeoutSeconds' ]]} rules={[{required: true}, {validator: (_, value: number) => value >= form.getFieldValue(['health', 'timeoutSeconds']) ? Promise.resolve() : Promise.reject(new Error('间隔不能小于单次超时'))}]}><InputNumber min={1} max={300} precision={0}/></Form.Item>
                        <Form.Item name={['health', 'attempts']} label="最大尝试次数" rules={[{required: true}]}><InputNumber min={1} max={60} precision={0}/></Form.Item>
                    </Space>
                </>}
                <Space><Button type="primary" htmlType="submit" loading={busy} disabled={readOnly}>保存运行配置</Button><Button disabled={busy} onClick={cancel}>取消编辑</Button></Space>
            </Form>}
        </>}
    </ProjectWorkspacePanel>;
}
