import {Children, useState, type ReactNode} from 'react';
import {DeploymentSummary} from './DeploymentConfigFields';
import {useQuery, useQueryClient} from '@tanstack/react-query';
import {Alert, Button, Descriptions, Drawer, Form, Input, Popconfirm, Select, Space, Spin, Table, Tag, Typography} from 'antd';
import {useBackendRuntime} from '@/hook/BackendRuntimeContext';
import {projectReleaseApi, type ReleasePlan} from '@/api/project-release-api';
import {TaskResultSummary} from './TaskResultFields';
import {TaskScheduleSummary} from './TaskScheduleFields';
import PlanDriftPanel from './PlanDriftPanel';
import PlanRecoveryPanel from './PlanRecoveryPanel';
import TaskArchivesPanel from './TaskArchivesPanel';
import InstallerObservationsPanel from './InstallerObservationsPanel';
import DesktopSessionPanel from './DesktopSessionPanel';
import DesktopBatchesPanel from './DesktopBatchesPanel';
import WindowsInstallerDownload from './WindowsInstallerDownload';
import TrafficReleasePanel from './TrafficReleasePanel';
import PlanKubernetesPanel from './PlanKubernetesPanel';
import WindowsContainerPanel from './WindowsContainerPanel';
import PlanAIRepairPanel from './PlanAIRepairPanel';
import LocalTaskDefinitionDownload from './LocalTaskDefinitionDownload';
import PlanSSHPreflight from './PlanSSHPreflight';
import PlanPreflightPanel from './PlanPreflightPanel';
import PlanProbePanel from './PlanProbePanel';
import PlanReviewPanel from './PlanReviewPanel';
import HostPreparationsPanel from './HostPreparationsPanel';
import PlanFileRunPanel from './PlanFileRunPanel';
import PlanServiceRunPanel from './PlanServiceRunPanel';
import PlanWindowsCompatibilityPanel from './PlanWindowsCompatibilityPanel';
import ProjectWorkspacePanel from './ProjectWorkspacePanel';

function PlanSection({title, expanded = false, children}: {title: string; expanded?: boolean; children: ReactNode}) {
    if (!Children.toArray(children).length) return null;
    return <details className="pr-plan-section" open={expanded}>
        <summary>{title}</summary>
        <div>{children}</div>
    </details>;
}

interface UnitPlansProps {
    projectId: string;
    unitId: string;
    initialPlanId?: string;
    initialCreate?: boolean;
    initialVersionId?: string;
    initialName?: string;
    execution?: string;
    executionKind?: string;
    onSelectPlan?: (id?: string) => void;
    onClose: () => void;
}

export default function UnitPlansPanel({projectId, unitId, initialPlanId, initialCreate, initialVersionId, initialName, execution, executionKind, onSelectPlan, onClose}: UnitPlansProps) {
    const {account, capabilities} = useBackendRuntime();
    const client = useQueryClient();
    const key = ['project-release-plans', account.id, projectId];
    const query = useQuery({queryKey: key, queryFn: () => projectReleaseApi.plans(projectId), retry: false, refetchInterval: 15000});
    const configuration = useQuery({queryKey: ['project-release-configuration', account.id, projectId], queryFn: () => projectReleaseApi.configuration(projectId), retry: false, refetchInterval: 15000});
    const versions = useQuery({queryKey: ['project-release-versions', account.id, projectId], queryFn: () => projectReleaseApi.versions(projectId), retry: false});
    const targets = useQuery({queryKey: ['project-release-targets', account.id, projectId, unitId], queryFn: () => projectReleaseApi.targets(projectId, unitId), retry: false, refetchInterval: 15000});
    const [localPlan, setLocalPlan] = useState(initialPlanId);
    const selected = onSelectPlan ? initialPlanId : localPlan;
    const setSelected = onSelectPlan ?? setLocalPlan;
    const detail = useQuery({queryKey: [...key, selected], queryFn: () => projectReleaseApi.plan(projectId, selected!), enabled: !!selected, retry: false, refetchInterval: 15000});
    const [creating, setCreating] = useState<'plan' | 'promotion' | undefined>(initialCreate ? 'plan' : undefined);
    const [busy, setBusy] = useState(false);
    const [error, setError] = useState('');
    const [form] = Form.useForm<{name: string; releaseVersionId: string; promotionSourcePlanId?: string}>();
    const versionId = Form.useWatch('releaseVersionId', form);
    const version = useQuery({queryKey: ['project-release-versions', account.id, projectId, versionId], queryFn: () => projectReleaseApi.version(projectId, versionId), enabled: !!versionId, retry: false});
    const unit = configuration.data?.units.find(u => u.id === unitId);
    const component = configuration.data?.components.find(c => c.id === unit?.componentId);
    const environment = configuration.data?.environments.find(e => e.id === unit?.environmentId);
    const promotionSources = query.data?.items.filter(plan => {
        const source = configuration.data?.units.find(item => item.id === plan.unitId);
        const tier = configuration.data?.environments.find(item => item.id === source?.environmentId)?.tier;
        return source && unit && source.componentId === unit.componentId && source.mode === unit.mode
            && source.targetOS === unit.targetOS && source.targetArch === unit.targetArch && source.artifactId === unit.artifactId
            && (tier === 'test' || tier === 'staging');
    }) ?? [];
    const readOnly = !query.data?.canEdit || !targets.data?.canEdit || !!query.error || !!configuration.error || !!targets.error;
    const atLimit = !query.data || query.data.items.length >= query.data.maxCount;
    const compatible = version.data?.artifacts.some(a => a.id === unit?.artifactId && a.componentId === unit.componentId && a.targetOS === unit.targetOS && a.targetArch === unit.targetArch && a.contentAvailable && a.platformReport?.status !== 'conflict');
    const targetsAllowed = !!targets.data?.items.length && targets.data.items.every(t => !!t.asset);
    const runtimeConfigured = unit?.mode === 'files' || unit?.runtimeConfigured;
    const refresh = () => Promise.all([
        client.invalidateQueries({queryKey: key}),
        client.invalidateQueries({queryKey: ['project-release-configuration', account.id, projectId]}),
        client.invalidateQueries({queryKey: ['project-release-versions', account.id, projectId]}),
        client.invalidateQueries({queryKey: ['project-release-targets', account.id, projectId, unitId]}),
        client.invalidateQueries({queryKey: ['project-release-projects', account.id]}),
    ]);
    const create = async () => {
        const values = await form.validateFields();
        if (!creating || !unit || !component || !environment || !version.data || version.data.id !== values.releaseVersionId ||
            !compatible || !targetsAllowed || !runtimeConfigured || version.error || readOnly || atLimit || busy) return;
        if (creating === 'promotion' && !values.promotionSourcePlanId) return;
        setBusy(true); setError('');
        try {
            const result = await projectReleaseApi.createPlan(projectId, {name: values.name, promotionSourcePlanId: creating === 'promotion' ? values.promotionSourcePlanId : undefined, unitId, releaseVersionId: values.releaseVersionId, manifestSha256: version.data.manifestSha256, unitVersion: unit.version, componentVersion: component.version, environmentVersion: environment.version});
            setCreating(undefined); form.resetFields(); setSelected(result.id); await refresh();
        } catch (cause) {setError((cause as Error).message); await refresh();} finally {setBusy(false);}
    };
    const remove = async (p: ReleasePlan) => {
        setBusy(true); setError('');
        try {await projectReleaseApi.deletePlan(projectId, p.id); if (selected === p.id) setSelected(undefined); await refresh();}
        catch (cause) {setError((cause as Error).message);} finally {setBusy(false);}
    };
    const data = detail.data?.unitId === unitId ? detail.data : undefined;
    const snapshot = data?.snapshot;
    return <ProjectWorkspacePanel title={`${unit?.name ?? '部署单元'} · 发布计划`} open size={1000} onClose={onClose} closable={!busy} maskClosable={!busy}>
        <Button type="link" style={{paddingInlineStart: 0}} disabled={busy} onClick={onClose}>{initialCreate ? '返回选择版本与目标' : '返回发布计划'}</Button>
        <Alert showIcon type="info" title="固定当前配置为计划定义，保存后不可修改。" description={capabilities.features['projects.preflight']?.state === 'available' ? '保存运行配置、普通变量、密钥版本引用和目标资产清单；后续修改配置需要创建新计划。可在详情中运行控制面预检；启用主机探测能力后，可通过绑定的 Agent 获取只读主机信息。可按服务端能力申请审批；可用的发布模式会在计划详情中显示。' : '保存运行配置、普通变量、密钥版本引用和目标资产清单；后续修改配置需要创建新计划。主机探测以服务端能力为准，可按服务端能力申请审批；可用的发布模式会在计划详情中显示。'}/>
        {(error || query.error || configuration.error || versions.error || targets.error || version.error) && <Alert style={{marginBlock: 12}} type="error" title={error || query.error?.message || configuration.error?.message || versions.error?.message || targets.error?.message || version.error?.message}/>}
        <Space wrap style={{marginBlock: 16}}>
            <Button type="primary" disabled={readOnly || busy || !!creating || !versions.data?.items.length || (query.data?.items.length ?? 0) >= (query.data?.maxCount ?? 100)} onClick={() => {setError(''); form.resetFields(); setCreating('plan');}}>创建计划定义</Button>
            {environment?.tier === 'production' && capabilities.features['projects.plan-promotion']?.state === 'available' && <Button disabled={readOnly || busy || !!creating || (query.data?.items.length ?? 0) >= (query.data?.maxCount ?? 100)} onClick={() => {setError(''); form.resetFields(); setCreating('promotion');}}>从已验证计划晋级</Button>}
            <Button disabled={busy} loading={query.isFetching} onClick={() => void refresh()}>刷新</Button>
            <Typography.Text type="secondary">项目计划 {query.data?.items.length ?? 0} / {query.data?.maxCount ?? 100}</Typography.Text>
        </Space>
        {creating && <Form form={form} initialValues={{releaseVersionId: initialVersionId, name: initialName}} layout="vertical" disabled={readOnly || busy} onFinish={() => void create()}>
            <Form.Item name="name" label="计划标识" extra="项目内唯一，保存后不可修改。" rules={[{required: true}, {pattern: /^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$/, message: '使用 1–64 位字母、数字、点、下划线或连字符，以字母或数字开头'}]}><Input maxLength={64} placeholder="例如 api-test-1.0.0"/></Form.Item>
            {creating === 'promotion' && <Form.Item name="promotionSourcePlanId" label="测试或预发布源计划" rules={[{required:true, message:'请选择源计划'}]} extra="保存时核对源计划全部目标的成功发布回执。生产草案沿用相同制品，执行前须取得生产环境审批。">
                <Select placeholder="选择同组件、同平台和同运行方式的源计划" options={promotionSources.map(plan => ({value:plan.id,label:plan.name}))} onChange={id => form.setFieldValue('releaseVersionId', promotionSources.find(plan => plan.id === id)?.releaseVersionId)}/>
            </Form.Item>}
            <Form.Item name="releaseVersionId" label="固定版本组合" rules={[{required: true}]}><Select disabled={creating === 'promotion'} placeholder="选择包含本单元当前制品的组合" options={versions.data?.items.map(v => ({value: v.id, label: `${v.name} · ${v.itemCount} 个条目`}))}/></Form.Item>
            <Descriptions column={2} items={[
                {key: 'component', label: '组件', children: component?.name}, {key: 'environment', label: '环境', children: environment?.name},
                {key: 'os', label: '平台', children: `${unit?.targetOS} / ${unit?.targetArch}`}, {key: 'mode', label: '运行方式', children: unit?.mode},
                {key: 'targets', label: '目标资产', children: targets.data?.items.map(target => target.asset?.name ?? '目标不可见').join('、') || '尚未关联'}, {key: 'runtime', label: '运行配置', children: runtimeConfigured ? '已定义或无需基础运行配置' : '尚未定义'},
            ]}/>
            {atLimit && query.data && <Alert type="warning" title="项目计划数已到上限，清理不再使用的计划后可继续。"/>}
            {!targetsAllowed && <Alert style={{marginBlock: 8}} type="warning" title="请先关联至少一台资产，并确保你仍有权访问全部目标。"/>}
            {!runtimeConfigured && <Alert style={{marginBlock: 8}} type="warning" title="请先保存部署单元的基础运行配置。"/>}
            {!!versionId && !version.isPending && !compatible && <Alert style={{marginBlock: 8}} type="warning" title="组合需包含本单元当前引用的同平台制品，且内容可用、无已知冲突。请先调整制品引用或版本组合。"/>}
            <Space style={{marginBlock: 16}}><Button type="primary" htmlType="submit" loading={busy} disabled={readOnly || atLimit || !compatible || !targetsAllowed || !runtimeConfigured || !!version.error || !!targets.error}>保存计划</Button><Button disabled={busy} onClick={() => setCreating(undefined)}>取消创建</Button></Space>
        </Form>}
        {query.isPending ? <Spin/> : <Table<ReleasePlan> rowKey="id" dataSource={query.data?.items.filter(p => p.unitId === unitId)} pagination={{pageSize: 10, showSizeChanger: false}} scroll={{x: 700}} columns={[
            {title: '计划标识', dataIndex: 'name'}, {title: '状态', render: () => <Tag>仅定义</Tag>}, {title: '目标数', dataIndex: 'targetCount'},
            {title: '快照摘要', dataIndex: 'snapshotSha256', render: v => <Typography.Text code>{v.slice(0, 16)}</Typography.Text>},
            {title: '操作', render: (_, p) => <Space><Button onClick={() => setSelected(p.id)}>详情</Button><Popconfirm title={`删除计划定义 ${p.name}？`} description="释放此计划对版本组合、配置、资产和密钥版本的引用，不操作远端应用。" onConfirm={() => remove(p)}><Button danger disabled={readOnly || busy}>删除</Button></Popconfirm></Space>},
        ]}/>}
        <Drawer title={data?.name || '发布计划快照'} open={!!selected} size={850} onClose={() => setSelected(undefined)}>
            {detail.isPending ? <Spin/> : detail.error ? <Alert type="error" title={detail.error.message}/> : !data || !snapshot ? <Alert type="warning" title="此部署单元没有这份计划"/> : <>
                <Descriptions column={{xs: 1, sm: 2}} size="small" style={{marginBlockEnd: 16}} items={[
                    {key: 'component', label: '组件', children: snapshot.component.name},
                    {key: 'version', label: '版本组合', children: versions.data?.items.find(v => v.id === data.releaseVersionId)?.name ?? '—'},
                    {key: 'environment', label: '环境', children: snapshot.environment.name},
                    {key: 'unit', label: '部署单元', children: snapshot.unit.name},
                    {key: 'targets', label: '固定目标', children: data.targetCount + ' 个'},
                ]}/>
                <Alert showIcon type={data.configurationChanged ? 'warning' : 'info'} title={data.configurationChanged ? '当前配置已变化，原计划快照保持不变。' : '当前项目配置与快照一致。'} description="此处比较项目配置；主机能力、当前资产授权和制品内容会在具体执行入口重新核验。可执行的发布方式以本页显示的操作为准。"/>
                {data.snapshotRedacted && <Alert style={{marginBlock: 12}} type="warning" title="部分目标已不可访问，已隐藏资产信息。快照摘要对应服务端保存的完整快照。"/>}
                <PlanSection title="检查与审批" expanded={!execution}>
                    {capabilities.features['projects.preflight']?.state === 'available' && <PlanPreflightPanel projectId={projectId} plan={data}/>}
                    {capabilities.features['projects.ssh-preflight']?.state === 'available' && snapshot.unit.targetOS === 'linux' && snapshot.runtime?.deployment && <PlanSSHPreflight key={account.id + data.id} projectId={projectId} plan={data}/>}
                    {capabilities.features['projects.probes']?.state === 'available' && <PlanProbePanel key={data.id} projectId={projectId} plan={data}/>}
                    {capabilities.features['projects.reviews']?.state === 'available' && <PlanReviewPanel key={data.id} projectId={projectId} plan={data}/>}
                    {capabilities.features['projects.host-preparations']?.state === 'available' && <HostPreparationsPanel key={account.id+data.id} projectId={projectId} plan={data}/>}
                </PlanSection>
                <PlanSection title="各目标执行情况" expanded={!!execution}>
                    {(((snapshot.unit.mode === 'files' && capabilities.features['projects.files-deploy']?.state === 'available') || (snapshot.unit.mode === 'docker-compose' && capabilities.features['projects.compose-deploy']?.state === 'available')) && snapshot.unit.targetOS === 'linux' || (snapshot.unit.mode === 'iis-static' || snapshot.unit.mode === 'iis-aspnet' || (snapshot.unit.mode === 'iis-proxy' && capabilities.features['projects.iis-proxy']?.state === 'available')) && snapshot.unit.targetOS === 'windows' && capabilities.features['projects.iis-deploy']?.state === 'available') && <PlanFileRunPanel key={data.id} selectedRun={executionKind === 'file' ? execution : undefined} projectId={projectId} plan={data} onPlanPrepared={setSelected}/>}
                    {capabilities.features['projects.systemd-deploy']?.state === 'available' && snapshot.unit.mode === 'systemd' && snapshot.unit.targetOS === 'linux' && <PlanServiceRunPanel key={data.id} selectedRun={executionKind === 'systemd' ? execution : undefined} projectId={projectId} plan={data} onPlanPrepared={setSelected}/>}
                    {capabilities.features['projects.windows-plan-compatibility']?.state === 'available' && snapshot.unit.mode === 'windows-service' && snapshot.unit.targetOS === 'windows' && <PlanWindowsCompatibilityPanel key={data.id} projectId={projectId} plan={data} onPlanPrepared={setSelected}/>}
                </PlanSection>
                <PlanSection title="固定配置与目标清单">
                    <Typography.Title level={5}>固定环境变量</Typography.Title>
                    <Table rowKey="name" size="small" dataSource={snapshot.variables} pagination={{pageSize: 5, showSizeChanger: false}} columns={[{title: '名称', dataIndex: 'name'}, {title: '值或固定密钥引用', render: (_, v) => <span style={{whiteSpace: 'pre-wrap', overflowWrap: 'anywhere'}}>{v.secretId ? `密钥 ${v.secretId} · 版本 ${v.secretVersion}` : v.value}</span>}]}/>
                    <Typography.Title level={5}>固定目标清单（资产信息按当前权限显示）</Typography.Title>
                    <Table rowKey="bindingId" size="small" dataSource={data.targets} pagination={{pageSize: 5, showSizeChanger: false}} columns={[{title: '资产', render: (_, t) => t.asset?.name ?? '不可访问'}, {title: '地址', render: (_, t) => t.asset?.host ?? '已隐藏'}, {title: '协议', render: (_, t) => t.asset?.protocol ?? '—'}]}/>
                    <details style={{marginBlock: 16}}><summary>技术详情 · 固定标识、摘要和运行配置</summary>
                    <Descriptions style={{marginBlock: 16}} column={1} items={[
                        {key: 'name', label: '计划', children: data.name}, {key: 'id', label: '固定 ID', children: data.id},
                        {key: 'sha', label: '快照 SHA-256', children: <Typography.Text copyable style={{wordBreak: 'break-all'}}>{data.snapshotSha256}</Typography.Text>},
                        {key: 'version', label: '版本组合 ID', children: snapshot.releaseVersionId},
                        ...(data.promotionSourcePlanId ? [{key:'sourcePlan',label:'晋级源计划',children:query.data?.items.find(plan => plan.id === data.promotionSourcePlanId)?.name ?? data.promotionSourcePlanId}] : []),
                        {key: 'unit', label: '部署定义', children: `${snapshot.unit.name} · ${snapshot.unit.targetOS}/${snapshot.unit.targetArch} · ${snapshot.unit.mode}`},
                        {key: 'environment', label: '环境', children: `${snapshot.environment.name} · ${snapshot.environment.tier}`},
                        {key: 'artifact', label: '制品 ID', children: snapshot.artifact.artifactId},
                        {key: 'artifact-sha', label: '制品 SHA-256', children: <Typography.Text copyable style={{wordBreak: 'break-all'}}>{snapshot.artifact.sha256}</Typography.Text>},
                    ]}/>
                    <Typography.Title level={5}>固定运行配置</Typography.Title>
                    {snapshot.runtime ? <Descriptions column={1} size="small" items={[
                        ...(snapshot.runtime.process ? [
                            {key: 'executable', label: '启动程序', children: <Typography.Text code style={{overflowWrap: 'anywhere'}}>{snapshot.runtime.process.executable}</Typography.Text>},
                            {key: 'directory', label: '工作目录', children: <Typography.Text code style={{overflowWrap: 'anywhere'}}>{snapshot.runtime.process.workingDirectory}</Typography.Text>},
                            {key: 'arguments', label: '有序参数', children: <span style={{overflowWrap: 'anywhere'}}>{snapshot.runtime.process.arguments?.length ? snapshot.runtime.process.arguments.map(a => JSON.stringify(a)).join(' · ') : '无'}</span>},
                            {key: 'timeouts', label: '进程超时', children: `启动 ${snapshot.runtime.process.startTimeoutSeconds} 秒 · 停止 ${snapshot.runtime.process.stopTimeoutSeconds} 秒 · 运行 ${snapshot.runtime.process.runTimeoutSeconds ? `${snapshot.runtime.process.runTimeoutSeconds} 秒` : '不限时'}`},
                        ] : []),
                        {key: 'health', label: '健康检查', children: snapshot.runtime.health.kind === 'none' ? '未配置' : `${snapshot.runtime.health.kind.toUpperCase()} · 端口 ${snapshot.runtime.health.port}${snapshot.runtime.health.kind === 'http' ? ` · ${snapshot.runtime.health.path} · 期望状态 ${snapshot.runtime.health.expectedStatus} · TLS ${snapshot.runtime.health.tls ? '开启' : '关闭'}` : ''}`},
                        ...(snapshot.runtime.health.kind !== 'none' ? [{key: 'health-timing', label: '检查参数', children: `单次超时 ${snapshot.runtime.health.timeoutSeconds} 秒 · 间隔 ${snapshot.runtime.health.intervalSeconds} 秒 · 最多 ${snapshot.runtime.health.attempts} 次`}] : []),
                    ]}/> : <Typography.Paragraph type="secondary">无基础运行配置</Typography.Paragraph>}
                    <Typography.Title level={5}>固定发布目录与专用配置</Typography.Title>
                    <DeploymentSummary config={snapshot.runtime?.deployment}/>
                    </details>
                </PlanSection>
                <PlanSection title="安装与任务">
                    {capabilities.features['projects.windows-installers']?.state === 'available' && snapshot.unit.targetOS === 'windows' && ['files','desktop'].includes(snapshot.unit.mode) && <><WindowsInstallerDownload projectId={projectId} plan={data}/><InstallerObservationsPanel projectId={projectId} plan={data}/></>}
                    {capabilities.features['projects.desktop-session']?.state === 'available' && snapshot.unit.targetOS === 'windows' &&
                        ['desktop','files'].includes(snapshot.unit.mode) && !snapshot.variables?.length && !data.snapshotRedacted &&
                        <DesktopSessionPanel key={account.id+data.id} projectId={projectId} plan={data}/>}
                    {capabilities.features['projects.desktop-batches']?.state === 'available' && snapshot.unit.targetOS === 'windows' &&
                        ['desktop','files'].includes(snapshot.unit.mode) && !snapshot.variables?.length && !data.snapshotRedacted &&
                        <DesktopBatchesPanel key={data.id} projectId={projectId} plan={data}/>}
                    {capabilities.features['projects.task-archives']?.state === 'available' && snapshot.unit.mode === 'task' && <TaskArchivesPanel projectId={projectId} plan={data}/>}
                    {snapshot.runtime?.taskResult && <TaskResultSummary contract={snapshot.runtime.taskResult}/>}
                    {capabilities.features['projects.local-task-export']?.state === 'available' && snapshot.unit.mode === 'task' &&
                        <LocalTaskDefinitionDownload key={account.id + data.id} projectId={projectId} plan={data}/>}
                    {snapshot.unit.mode === 'task' && (snapshot.runtime?.taskSchedule || capabilities.features['projects.task-schedules']?.state === 'available') &&
                        <TaskScheduleSummary schedule={snapshot.runtime?.taskSchedule}/>}
                </PlanSection>
                <PlanSection title="异常核实与恢复">
                    {capabilities.features['projects.ai-repair']?.state === 'available' && !data.snapshotRedacted &&
                        (['docker-compose', 'iis-static', 'iis-aspnet', 'iis-proxy', 'windows-service', 'systemd'].includes(snapshot.unit.mode) || snapshot.unit.mode === 'files' && snapshot.unit.targetOS === 'linux') &&
                        <PlanAIRepairPanel key={data.id} projectId={projectId} plan={data} onOpenPlan={setSelected}/>}
                    {capabilities.features['projects.recovery']?.state === 'available' && (['docker-compose','iis-static','iis-aspnet','iis-proxy','windows-service','systemd'].includes(snapshot.unit.mode) || snapshot.unit.mode === 'files' && snapshot.unit.targetOS === 'linux') && <><PlanRecoveryPanel projectId={projectId} planId={data.id}/><PlanDriftPanel projectId={projectId} planId={data.id}/></>}
                </PlanSection>
                {capabilities.features['projects.traffic-release']?.state === 'available' && !data.snapshotRedacted &&
                    (['systemd','docker-compose','windows-service','iis-static','iis-aspnet','iis-proxy'].includes(snapshot.unit.mode) || snapshot.unit.mode === 'files' && snapshot.unit.targetOS === 'linux') &&
                    <TrafficReleasePanel key={data.id} projectId={projectId} plan={data}/>}
                {capabilities.features['projects.windows-containers']?.state === 'available' && snapshot.unit.mode === 'windows-container' && !data.snapshotRedacted &&
                    <WindowsContainerPanel key={data.id} projectId={projectId} plan={data}/>}
                {capabilities.features['projects.kubernetes']?.state === 'available' && snapshot.unit.mode === 'kubernetes' && !data.snapshotRedacted &&
                    <PlanKubernetesPanel key={data.id} projectId={projectId} plan={data}/>}
            </>}
        </Drawer>
    </ProjectWorkspacePanel>;
}
