import {useState} from 'react';
import {useQuery} from '@tanstack/react-query';
import {Alert, Button, Descriptions, Empty, Form, Input, Segmented, Select, Space, Spin, Table, Typography} from 'antd';
import {Link, useLocation, useSearchParams} from 'react-router-dom';
import {projectReleaseApi, type ProjectConfiguration, type ReleasePlan} from '@/api/project-release-api';
import {useBackendRuntime} from '@/hook/BackendRuntimeContext';
import ProjectReleaseHistory from './ProjectReleaseHistory';
import UnitPlansPanel from './UnitPlansPanel';

function releaseLink(fields: Record<string, string> = {}) {
    return '?' + new URLSearchParams({view: 'releases', ...fields});
}

function selectedId(requested: string | null, items: {id: string}[]) {
    if (requested !== null) return items.find(item => item.id === requested)?.id ?? '';
    return items.length === 1 ? items[0].id : '';
}

function ReleaseStart({configuration, planName}: {configuration: ProjectConfiguration; planName?: string}) {
    const {account, capabilities} = useBackendRuntime();
    const [params, setParams] = useSearchParams();
    const {project, components, environments, units} = configuration;
    const componentId = selectedId(params.get('component'), components);
    const candidates = units.filter(unit => unit.componentId === componentId && environments.some(e => e.id === unit.environmentId &&
        (project.accessRole === 'owner' || !e.policy || e.policy.configure.includes(account.id))));
    const environmentsForComponent = environments.filter(e => candidates.some(u => u.environmentId === e.id));
    const environmentId = selectedId(params.get('environment'), environmentsForComponent);
    const choices = candidates.filter(u => u.environmentId === environmentId);
    const unit = choices.find(u => u.id === params.get('unit')) ?? (!params.has('unit') && choices.length === 1 ? choices[0] : undefined);
    const versions = useQuery({queryKey: ['project-release-versions', account.id, project.id], queryFn: () => projectReleaseApi.versions(project.id), retry: false});
    const items = versions.data?.items ?? [];
    const versionId = selectedId(params.get('version'), items);
    const version = useQuery({queryKey: ['project-release-versions', account.id, project.id, versionId], enabled: !!versionId, retry: false,
        queryFn: () => projectReleaseApi.version(project.id, versionId)});
    const targets = useQuery({queryKey: ['project-release-targets', account.id, project.id, unit?.id], enabled: !!unit, retry: false,
        queryFn: () => projectReleaseApi.targets(project.id, unit!.id), refetchInterval: 15000});
    const change = (field: string, value: string, clear: string[] = []) => {
        const next = new URLSearchParams(params);
        next.set(field, value);
        clear.forEach(key => next.delete(key));
        setParams(next, {state: {releasePlanName: planName}});
    };
    const selections = new URLSearchParams({view: 'releases', start: '1'});
    for (const [key, value] of Object.entries({component: componentId, version: versionId, environment: environmentId, unit: unit?.id})) {
        if (value || params.has(key)) selections.set(key, value || params.get(key) || '');
    }
    const setup = (view: string, label: string, extra: Record<string, string> = {}) =>
        <Link to={'?' + new URLSearchParams({view, ...extra, returnTo: '?' + selections})} state={{releasePlanName: planName}}>{label}</Link>;
    const artifact = version.data?.artifacts.find(a => a.id === unit?.artifactId && a.componentId === componentId && a.targetOS === unit.targetOS && a.targetArch === unit.targetArch);
    const accessible = !!targets.data?.items.length && targets.data.items.every(t => t.asset);
    const configured = unit?.mode === 'files' || unit?.runtimeConfigured;
    const valid = !!(unit && versionId && version.data?.id === versionId && targets.data?.canEdit && !targets.error && accessible && configured && artifact?.contentAvailable && artifact.platformReport?.status !== 'conflict' && !versions.error && !version.error);
    const unavailable = [
        params.get('component') && !componentId && '组件',
        params.get('environment') && !environmentId && '环境',
        params.get('unit') && !unit && '部署单元',
        params.get('version') && versions.isSuccess && !versionId && '版本组合',
    ].filter(Boolean);
    const error = versions.error || version.error || targets.error;
    return <section>
        <Typography.Title level={4}>选择版本与部署目标</Typography.Title>
        {!!unavailable.length && <Alert type="warning" showIcon title={'请重新选择' + unavailable.join('、')} description="原选择已不可用，或与当前组件、环境及权限不匹配。"/>}
        <Form layout="vertical" style={{maxWidth: 740}}>
            <Form.Item label="应用组件">{components.length ? <Select aria-label="应用组件" value={componentId || undefined} placeholder="选择应用组件"
                options={components.map(c => ({label: c.name, value: c.id}))} onChange={v => change('component', v, ['unit', 'environment'])}/> : setup('components', '创建第一个组件')}</Form.Item>
            <Form.Item label="版本组合" extra={<Space wrap>
                {capabilities.features['projects.artifacts']?.state === 'available' && setup('artifacts', '上传或查看制品')}
                {capabilities.features['projects.sources']?.state === 'available' && setup('sources', '从项目来源获取制品')}
            </Space>}>{versions.isPending ? <Spin size="small"/> : items.length ? <Select aria-label="版本组合" value={versionId || undefined} placeholder="选择固定版本组合"
                options={items.map(v => ({label: v.name, value: v.id}))} onChange={v => change('version', v)}/> : setup('versions', '创建版本组合')}</Form.Item>
            {componentId && <Form.Item label="部署环境">{environmentsForComponent.length ? <Select aria-label="部署环境" value={environmentId || undefined} placeholder="选择部署环境"
                options={environmentsForComponent.map(e => ({label: e.name, value: e.id}))} onChange={v => change('environment', v, ['unit'])}/> :
                <Space wrap>{environments.length ? '此组件还没有部署单元。' : '项目还没有环境。'}{environments.length ? setup('units', '创建部署单元') : setup('environments', '创建环境')}</Space>}</Form.Item>}
            {choices.length > 0 && <Form.Item label="部署单元"><Select aria-label="部署单元" placeholder="选择部署单元" value={unit?.id} onChange={v => change('unit', v)}
                options={choices.map(u => ({value: u.id, label: u.name + ' · ' + u.targetOS + ' / ' + u.targetArch}))}/></Form.Item>}
        </Form>
        {error && <Alert type="error" showIcon title={error.message}/>}
        {unit && <Space orientation="vertical" style={{width: '100%', marginBlock: 12}}>
            {targets.isPending ? <Spin size="small"/> : <Descriptions size="small" column={1} items={[
                {key: 'targets', label: '目标资产', children: targets.data?.items.length ? targets.data.items.map(t => t.asset?.name ?? '目标不可见').join('、') : '尚未关联'},
                {key: 'artifact', label: '版本内制品', children: artifact ? artifact.version : '尚未匹配'},
            ]}/>}
            {!targets.isPending && !targets.error && !accessible && <Alert type="warning" showIcon title={targets.data?.items.length ? '需要取得所有目标资产的访问权限' : '此部署单元尚未关联目标资产'}
                action={setup('targets', '查看目标资产', {unitId: unit.id})}/>}
            {!configured && <Alert type="warning" showIcon title="部署单元还缺少运行配置" action={setup('runtime', '配置运行方式', {unitId: unit.id})}/>}
            {version.data && (!artifact?.contentAvailable || artifact.platformReport?.status === 'conflict') && <Alert type="warning" showIcon title="版本组合需包含单元引用的同平台可用制品"
                action={setup('unit-artifact', '检查制品引用', {unitId: unit.id})}/>}
            {targets.data && !targets.data.canEdit && <Alert type="info" showIcon title="当前账号无权配置此部署单元"/>}
        </Space>}
        <Space wrap style={{marginBlock: 12}}>
            <Button type="primary" disabled={!valid} onClick={() => {if (unit && valid) setParams(new URLSearchParams({view: 'releases', unitId: unit.id, create: '1', version: versionId, returnTo: '?' + selections}), {state: {releasePlanName: planName}});}}>下一步 · 确认固定计划</Button>
            <Link to={releaseLink()}>返回发布计划</Link>
        </Space>
    </section>;
}

export default function ProjectReleasesWorkspace({configuration}: {configuration: ProjectConfiguration}) {
    const {account, capabilities} = useBackendRuntime();
    const proposedName = useLocation().state?.releasePlanName;
    const planName = typeof proposedName === 'string' && /^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$/.test(proposedName) ? proposedName : undefined;
    const [params, setParams] = useSearchParams();
    const [filter, setFilter] = useState('');
    const {project, units, environments} = configuration;
    const available = capabilities.features['projects.plans']?.state === 'available';
    const plans = useQuery({queryKey: ['project-release-plans', account.id, project.id], queryFn: () => projectReleaseApi.plans(project.id), enabled: available, retry: false, refetchInterval: 15000});
    const versions = useQuery({queryKey: ['project-release-versions', account.id, project.id], queryFn: () => projectReleaseApi.versions(project.id), enabled: available, retry: false});
    const editableEnvironments = environments.filter(e => project.accessRole === 'owner' || !e.policy || e.policy.configure.includes(account.id));
    const canStart = !!plans.data?.canEdit && !plans.error && !project.archived && (!environments.length || editableEnvironments.length > 0);
    const canDeploy = project.accessRole === 'owner' || editableEnvironments.some(e => e.policy?.deploy.includes(account.id));
    const unitId = params.get('unitId');
    const planId = params.get('planId') || undefined;
    const listTab = params.has('runId') || params.get('tab') === 'history' ? 'history' : 'plans';
    const list = (plans.data?.items ?? []).filter(p => {
        const unit = units.find(u => u.id === p.unitId);
        return [p.name, unit?.name, environments.find(e => e.id === unit?.environmentId)?.name, versions.data?.items.find(v => v.id === p.releaseVersionId)?.name]
            .some(value => value?.toLowerCase().includes(filter.trim().toLowerCase()));
    });
    if (!available) return <Alert type="info" title="当前服务未启用发布计划"/>;
    if (params.get('start') === '1' || params.get('create') === '1') {
        if (plans.isPending) return <Spin/>;
        if (!canStart) return <Alert type="info" showIcon title={plans.error?.message || '当前项目或角色不允许创建计划'} action={<Link to={releaseLink()}>查看发布计划</Link>}/>;
    }
    if (params.get('start') === '1') return <ReleaseStart configuration={configuration} planName={planName}/>;
    if (unitId && !units.some(u => u.id === unitId)) return <Empty description="当前项目没有这个部署单元"><Link to={releaseLink()}>返回发布计划</Link></Empty>;
    if (unitId) return <UnitPlansPanel key={unitId + (params.get('create') ?? '')} projectId={project.id} unitId={unitId} initialPlanId={planId}
        onSelectPlan={id => setParams({view: 'releases', unitId, ...(id ? {planId: id} : {})})}
        initialCreate={params.get('create') === '1' && canStart} initialVersionId={params.get('version') ?? undefined} initialName={planName}
        execution={params.get('execution') ?? undefined} executionKind={params.get('executionKind') ?? undefined}
        onClose={() => {
            const previous = new URLSearchParams(params.get('returnTo') ?? '');
            if (previous.get('view') === 'releases' && previous.get('start') === '1') setParams(previous, {state: {releasePlanName: planName}});
            else setParams({view: 'releases'});
        }}/>;
    return <section>
        <div className="pr-release-toolbar">
            <Segmented aria-label="发布视图" value={listTab} onChange={tab => setParams({view: 'releases', tab})}
                options={[{value: 'plans', label: '发布计划'}, {value: 'history', label: '发布记录'}]}/>
            {canStart && <Button type="primary" onClick={() => setParams({view: 'releases', start: '1'})}>{canDeploy ? '发起发布' : '准备发布计划'}</Button>}
        </div>
        {listTab === 'history' ? <ProjectReleaseHistory projectId={project.id}/> : <>
            <Input.Search aria-label="搜索发布计划" placeholder="搜索计划、环境、单元或版本" allowClear value={filter} onChange={e => setFilter(e.target.value)} style={{maxWidth: 340, marginBlockEnd: 12}}/>
            {(plans.error || versions.error) && <Alert type="error" title={plans.error?.message || versions.error?.message}/>}
            <Table<ReleasePlan> rowKey="id" loading={plans.isPending} dataSource={plans.error ? [] : list} scroll={{x: 680}} pagination={{pageSize: 10, showSizeChanger: false}}
                locale={{emptyText: filter ? '没有匹配的计划' : '尚未保存发布计划'}} columns={[
                    {title: '固定计划', render: (_, p) => <Link to={releaseLink({unitId: p.unitId, planId: p.id})}>{p.name}</Link>},
                    {title: '环境 / 部署单元', render: (_, p) => {
                        const unit = units.find(u => u.id === p.unitId);
                        return <>{environments.find(e => e.id === unit?.environmentId)?.name ?? '—'}<div>{unit?.name ?? '—'}</div></>;
                    }},
                    {title: '版本组合', render: (_, p) => versions.data?.items.find(v => v.id === p.releaseVersionId)?.name ?? '—'},
                    {title: '固定目标', render: (_, p) => p.targetCount + ' 个'},
                    {title: '保存时间', render: (_, p) => new Date(p.createdAt).toLocaleString()},
                ]}/>
        </>}
    </section>;
}
