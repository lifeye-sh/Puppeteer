import {useState} from 'react';
import {Link, useLocation, useParams, useSearchParams} from 'react-router-dom';
import {ArrowLeft} from 'lucide-react';
import {useQuery, useQueryClient} from '@tanstack/react-query';
import {Alert, Button, Dropdown, Form, Input, Select, Space, Spin, Table, Tag, Typography, type MenuProps} from 'antd';
import Modal from '@/pages/backend/BackendFormModal';
import {useBackendRuntime} from '@/hook/BackendRuntimeContext';
import ProjectTargetsPanel from './ProjectTargetsPanel';
import ProjectMembersPanel from './ProjectMembersPanel';
import ProjectSecretsPanel from './ProjectSecretsPanel';
import EnvironmentVariablesPanel from './EnvironmentVariablesPanel';
import EnvironmentAccessPanel from './EnvironmentAccessPanel';
import UnitRuntimePanel from './UnitRuntimePanel';
import ProjectArtifactsPanel from './ProjectArtifactsPanel';
import ProjectSourcesPanel from './ProjectSourcesPanel';
import ProjectPlanServiceGrantsPanel from './ProjectPlanServiceGrantsPanel';
import ProjectRolloutsPanel from './ProjectRolloutsPanel';
import ProjectPlanSchedulesPanel from './ProjectPlanSchedulesPanel';
import ProjectPlanWebhooksPanel from './ProjectPlanWebhooksPanel';
import UnitArtifactPanel from './UnitArtifactPanel';
import ProjectVersionsPanel from './ProjectVersionsPanel';
import ProjectReleasesWorkspace from './ProjectReleasesWorkspace';
import ProjectReleaseHistory from './ProjectReleaseHistory';
import ProjectReleaseOverview from './ProjectReleaseOverview';
import ProjectWorkspaceNavigation, {workspaceEntries} from './ProjectWorkspaceNavigation';
import {ProjectPanelHost} from './ProjectWorkspacePanel';
import './project-workspace.css';
import {projectRoleLabels} from '@/api/project-release-api';
import {projectReleaseApi, type ConfigurationKind, type CatalogOption, type ProjectComponent, type ProjectEnvironment, type DeploymentUnit, type ComponentInput, type EnvironmentInput, type UnitInput} from '@/api/project-release-api';

type Row = ProjectComponent | ProjectEnvironment | DeploymentUnit;
type Editor = {kind: ConfigurationKind; row?: Row; locationKey: string};
type FormValues = ComponentInput & EnvironmentInput & UnitInput;
const titles: Record<ConfigurationKind, string> = {components: '组件', environments: '环境', units: '部署单元'};
const label = (options: CatalogOption[] | undefined, value: string) => options?.find(option => option.value === value)?.label ?? value;

export default function ProjectConfigurationPage() {
    const {id = ''} = useParams();
    return <ProjectWorkspace key={id} id={id}/>;
}

function ProjectWorkspace({id}: {id: string}) {
    const {account, capabilities} = useBackendRuntime();
    const location = useLocation();
    const [params, setParams] = useSearchParams();
    const view = params.get('view') || 'overview';
    const returnQuery = new URLSearchParams(params.get('returnTo') ?? '');
    const returnToWizard = returnQuery.get('view') === 'releases' && returnQuery.get('start') === '1';
    const navigate = (next: string, fields: Record<string,string> = {}) => {
        const target = new URLSearchParams({view: next,...fields});
        if (next === view && returnToWizard) target.set('returnTo', '?'+returnQuery.toString());
        setParams(target, {state: target.has('returnTo') ? location.state : undefined});
    };
    const client = useQueryClient();
    const [editor, setEditor] = useState<Editor>();
    const [deleting, setDeleting] = useState<{kind: ConfigurationKind; row: Row; locationKey: string}>();
    const [busy, setBusy] = useState(false);
    const [error, setError] = useState('');
    const [form] = Form.useForm<FormValues>();
    const key = ['project-release-configuration', account.id, id];
    const configuration = useQuery({queryKey: key, queryFn: () => projectReleaseApi.configuration(id), retry: false, refetchInterval: 15000});
    const catalogQuery = useQuery({queryKey: ['project-release-catalog', account.id], queryFn: projectReleaseApi.catalog});
    const catalog = catalogQuery.data;
    const data = configuration.data;
    const watchedKind = Form.useWatch('kind', form);
    const componentId = Form.useWatch('componentId', form);
    const targetOS = Form.useWatch('targetOS', form);
    const targetArch = Form.useWatch('targetArch', form);
    const component = data?.components.find(item => item.id === componentId);
    const availableModes = catalog?.modes.filter(mode => mode.systems.includes(targetOS)
        && (mode.value!=='windows-container'||targetArch==='amd64')
        && !!component && mode.kinds.includes(component.kind) && mode.runtimes.includes(component.runtime)) ?? [];
    const readOnly = !data || data.project.archived || data.project.accessRole === 'viewer' || !!configuration.error;
    const ownerCanView = data?.project.accessRole === 'owner' && !configuration.error;
    const available = (feature: string) => capabilities.features[feature]?.state === 'available';
    const entries = workspaceEntries.filter(entry => (!entry.owner || ownerCanView) &&
        (!entry.feature || available(entry.feature)) && (entry.view !== 'builds' || available('projects.sources')));
    const active = entries.find(entry => entry.view === view);
    const invalidate = () => Promise.all([
        client.invalidateQueries({queryKey: key}),
        client.invalidateQueries({queryKey: ['project-release-projects', account.id]}),
        client.invalidateQueries({queryKey: ['project-release-overview', account.id, id]}),
        client.invalidateQueries({queryKey: ['project-release-history', account.id, id]}),
    ]);
    const mutate = async (operation: () => Promise<unknown>) => {
        setBusy(true); setError('');
        try {
            await operation();
            setEditor(undefined);
            setDeleting(undefined);
            await invalidate();
        } catch (cause) {
            setError((cause as Error).message);
            await invalidate();
        } finally {setBusy(false);}
    };
    const open = (kind: ConfigurationKind, row?: Row) => {
        setError(''); form.resetFields();
        form.setFieldsValue(row ?? {name: '', slug: '', description: '', kind: 'web', runtime: 'nodejs', tier: 'test', targetOS: 'linux', targetArch: 'amd64',
            componentId: params.get('componentId') ?? undefined, environmentId: params.get('environmentId') ?? undefined});
        setEditor({kind, row, locationKey: location.key});
    };
    const save = async () => {
        if (!editor || readOnly) return;
        const values = await form.validateFields();
        const base = {name: values.name, slug: values.slug, description: values.description ?? '', version: editor.row?.version};
        const input = editor.kind === 'components' ? {...base, kind: values.kind, runtime: values.runtime}
            : editor.kind === 'environments' ? {...base, tier: values.tier}
                : {...base, componentId: values.componentId, environmentId: values.environmentId, targetOS: values.targetOS, targetArch: values.targetArch, mode: values.mode};
        await mutate(() => projectReleaseApi.saveConfiguration(id, editor.kind, input, editor.row?.id));
    };
    const canConfigure = (environmentId: string) => {
        const env = data?.environments.find(e => e.id === environmentId);
        return !readOnly && !!env && (data?.project.accessRole === 'owner' || !env.policy || env.policy.configure.includes(account.id));
    };
    const rowReadOnly = (kind: ConfigurationKind, row: Row) => readOnly || (kind === 'environments' ? !canConfigure(row.id) : kind === 'units' ? !canConfigure((row as DeploymentUnit).environmentId) : false);
    const actions = (kind: ConfigurationKind, row: Row) => {
        const disabled = rowReadOnly(kind, row) || busy;
        const links = kind === 'components' ? [{name: '关联部署单元', view: 'units', field: 'componentId'}] :
            kind === 'environments' ? [
                {name: '关联部署单元', view: 'units', field: 'environmentId'},
                {name: '环境变量', view: 'variables', field: 'environmentId', feature: 'projects.variables'},
                {name: '环境权限', view: 'environment-access', field: 'environmentId', feature: 'projects.environment-policy'},
            ] : [
                {name: '发布计划', view: 'releases', field: 'unitId', feature: 'projects.plans'},
                {name: '目标资产', view: 'targets', field: 'unitId', feature: 'projects.targets'},
                {name: '制品引用', view: 'unit-artifact', field: 'unitId', feature: 'projects.artifact-selection'},
                {name: '运行配置', view: 'runtime', field: 'unitId', feature: 'projects.runtime'},
            ];
        const [primary, ...secondary] = links.filter(link => !link.feature || available(link.feature));
        const to = (link: typeof links[number]) => '?' + new URLSearchParams({view: link.view, [link.field]: row.id});
        const items: MenuProps['items'] = [
            ...secondary.map(link => ({key: link.view, label: <Link to={to(link)}>{link.name}</Link>})),
            {key: 'edit', label: '编辑', disabled, onClick: () => open(kind, row)},
            {key: 'delete', label: '删除', danger: true, disabled, onClick: () => {setError(''); setDeleting({kind,row,locationKey:location.key});}},
        ];
        return <Space>{primary && <Link to={to(primary)}>{primary.name}</Link>}
            <Dropdown trigger={['click']} menu={{items}}><Button size="small" aria-label={row.name+' 的更多操作'}>更多</Button></Dropdown>
        </Space>;
    };
    if (configuration.isPending || catalogQuery.isPending) return <Spin description="正在读取项目配置…"/>;
    if (!data || !catalog || configuration.error) return <section className="nt-page"><Link to="/projects">返回项目列表</Link><Alert type="error" title={(configuration.error ?? catalogQuery.error)?.message ?? '无法读取项目配置'}/><Button onClick={() => {void configuration.refetch(); void catalogQuery.refetch();}}>重试</Button></section>;
    const commonColumns = [{title: '名称', dataIndex: 'name'}, {title: '标识', dataIndex: 'slug'}, {title: '说明', dataIndex: 'description', ellipsis: true}];
    const unitId = params.get('unitId');
    const environmentId = params.get('environmentId');
    const unit = unitId ? data.units.find(item => item.id === unitId) : data.units.length === 1 ? data.units[0] : undefined;
    const environment = environmentId ? data.environments.find(item => item.id === environmentId) : data.environments.length === 1 ? data.environments[0] : undefined;
    const unitView = ['targets','unit-artifact','runtime'].includes(view);
    const environmentView = ['variables','environment-access'].includes(view);
    const canDeploy = (item: DeploymentUnit) => {
        const env = data.environments.find(e => e.id === item.environmentId);
        return !readOnly && env && (ownerCanView || env.policy?.deploy.includes(account.id));
    };
    const canPrepare = data.units.some(item => canConfigure(item.environmentId));
    const canStart = data.units.some(item => canConfigure(item.environmentId) && canDeploy(item));
    const releaseAction = canStart ? '发起发布' : canPrepare ? '准备发布计划' : data.units.some(canDeploy) ? '查看发布计划' : '查看发布记录';
    const missing: ConfigurationKind|undefined = !data.components.length ? 'components' :
        !data.environments.length ? 'environments' : !data.units.length ? 'units' : undefined;
    const canCreateUnit = data.environments.some(env => canConfigure(env.id));
    const overviewAction = !readOnly && missing && (missing !== 'units' || canCreateUnit)
        ? <Button type="primary" onClick={() => open(missing)}>新建{titles[missing]}</Button>
        : available('projects.plans') ? <Button type="primary" onClick={() => navigate('releases',
            canPrepare ? {start:'1'} : {tab:data.units.some(canDeploy) ? 'plans' : 'history'})}>{releaseAction}</Button> : null;
    const filteredComponentId = params.get('componentId');
    const filteredUnits = data.units.filter(item => (!filteredComponentId || item.componentId === filteredComponentId) && (!environmentId || item.environmentId === environmentId));
    const closeSection = () => navigate('overview');
    const openPlan = (nextUnitId:string,planId:string) => navigate('releases',{unitId:nextUnitId,planId});
    const assistQuery = new URLSearchParams({assist: 'project-release', project: data.project.id});
    const assistUnit = unitId ?? (view === 'releases' ? params.get('unit') : null);
    if (assistUnit && data.units.some(item => item.id === assistUnit)) assistQuery.set('unit', assistUnit);
    return <section className="pr-workspace">
        <header className="pr-work-head">
            <div className="pr-project-identity">
                <Link to="/projects" className="pr-project-back" aria-label="返回我的项目" title="返回我的项目"><ArrowLeft size={17} aria-hidden="true"/></Link>
                <div><h1>{data.project.name}</h1>
                    <div className="pr-project-meta">
                        <span title="项目标识">{data.project.slug}</span>
                        <span title="我的角色">{projectRoleLabels[data.project.accessRole]}</span>
                        <span title="项目状态">{data.project.archived ? '已归档' : '使用中'}</span>
                    </div>
                </div>
            </div>
            <Space wrap>
                {available('ai.chat') && <Link to={'/ai?' + assistQuery}>小P发布助手</Link>}
                {view === 'overview' && <><Button loading={configuration.isFetching} onClick={() => void invalidate()}>刷新配置</Button>{overviewAction}</>}
            </Space>
        </header>
        <ProjectWorkspaceNavigation key={location.key} entries={entries} active={view}/>
        <div className="pr-work-content">
            {returnToWizard && <p><Link to={'?'+returnQuery.toString()} state={location.state}>返回发起发布</Link></p>}
            {data.project.archived && <Alert type="warning" showIcon title="项目已归档，恢复后可创建或修改配置。"/>}
            {(error || catalogQuery.error) && <Alert type="error" title={error || catalogQuery.error?.message}/>}
            {!active ? <Alert type="warning" showIcon title="当前功能不可用" action={<Link to="?view=overview">返回概览</Link>}/> :
            <ProjectPanelHost.Provider value={true}>
            {view === 'overview' && <>
                <div className="pr-work-stats">{(['components','environments','units'] as const).map(kind=>
                    <Link key={kind} to={'?view='+kind}><span>{titles[kind]}</span><b>{data[kind].length}</b></Link>)}</div>
                {missing && !data.project.archived && <section className="pr-work-card"><h2>首次发布准备</h2>
                    <p>{missing === 'components' ? '先添加要发布的应用组件，再为它配置环境。' :
                        missing === 'environments' ? '已添加组件。创建环境后，就能把组件部署到测试或生产环境。' :
                        '组件和环境已就绪。创建部署单元以选择部署方式、制品和目标资产。'}</p>
                </section>}
                {data.project.description && <p className="pr-work-muted">{data.project.description}</p>}
                {available('projects.plans') && <>
                    <ProjectReleaseOverview projectId={id} environments={data.environments}/>
                    <section className="pr-work-card"><h2>最近发布</h2><ProjectReleaseHistory projectId={id} compact/></section>
                </>}
            </>}
            {unitView && <><div className="pr-work-scope"><label htmlFor="pr-selected-unit">部署单元</label>
                <Select id="pr-selected-unit" value={unit?.id} placeholder="选择部署单元" showSearch optionFilterProp="label"
                    options={data.units.map(item=>({value:item.id,label:item.name}))} onChange={value=>navigate(view,{unitId:value})}/></div>
                {!unit && <Alert type="info" title={unitId ? '指定的部署单元不可用，请重新选择。' : data.units.length ? '请选择要查看的部署单元。' : '尚未创建部署单元。'} action={<Link to="?view=units">管理部署单元</Link>}/>}
            </>}
            {environmentView && <><div className="pr-work-scope"><label htmlFor="pr-selected-env">环境</label>
                <Select id="pr-selected-env" value={environment?.id} placeholder="选择环境" showSearch optionFilterProp="label"
                    options={data.environments.map(item=>({value:item.id,label:item.name}))} onChange={value=>navigate(view,{environmentId:value})}/></div>
                {!environment && <Alert type="info" title={environmentId ? '指定的环境不可用，请重新选择。' : data.environments.length ? '请选择要查看的环境。' : '尚未创建环境。'} action={<Link to="?view=environments">管理环境</Link>}/>}
            </>}
            {view === 'components' && <section className="pr-work-card"><h2>组件</h2>
                <Typography.Paragraph type="secondary">将前端、API、后台任务或桌面客户端拆成独立组件，分别选择应用类型与技术栈。</Typography.Paragraph>
                <Button type="primary" style={{marginBottom: 12}} disabled={readOnly || busy} onClick={() => open('components')}>新建组件</Button>
                <Table<ProjectComponent> rowKey="id" dataSource={data.components} pagination={{pageSize: 10, showSizeChanger: false}} scroll={{x: 700}} columns={[
                    ...commonColumns,
                    {title: '应用类型', dataIndex: 'kind', render: value => label(catalog.kinds, value)},
                    {title: '技术栈', dataIndex: 'runtime', render: value => label(catalog.runtimes, value)},
                    {title: '操作', render: (_, row) => actions('components', row)},
                ]}/>
            </section>}
            {view === 'environments' && <section className="pr-work-card"><h2>环境</h2>
                <Typography.Paragraph type="secondary">建立开发、测试、预发布或生产环境，配置普通变量及固定版本的密钥引用。通过环境权限管理配置、发布、审批和运维授权。</Typography.Paragraph>
                <Button type="primary" style={{marginBottom: 12}} disabled={readOnly || busy} onClick={() => open('environments')}>新建环境</Button>
                <Table<ProjectEnvironment> rowKey="id" dataSource={data.environments} pagination={{pageSize: 10, showSizeChanger: false}} scroll={{x: 600}} columns={[
                    ...commonColumns, {title: '环境分类', dataIndex: 'tier', render: value => <Tag color={value === 'production' ? 'red' : 'blue'}>{label(catalog.tiers, value)}</Tag>},
                    {title: '操作', render: (_, row) => actions('environments', row)},
                ]}/>
            </section>}
            {view === 'units' && <section className="pr-work-card"><h2>部署单元</h2>
                <Typography.Paragraph type="secondary">把组件关联到环境，再指定目标系统、架构和运行方式。此处的兼容检查不代表目标资产已通过部署预检。</Typography.Paragraph>
                <Button type="primary" style={{marginBottom: 12}} disabled={readOnly || busy || !data.components.length || !canCreateUnit} onClick={() => open('units')}>新建部署单元</Button>
                {(!data.components.length || !data.environments.length) && <Typography.Paragraph type="secondary">请先创建组件和环境。</Typography.Paragraph>}
                {(filteredComponentId || environmentId) && <p>当前筛选 {[
                    filteredComponentId && (data.components.find(item => item.id === filteredComponentId)?.name ?? '不可用的组件'),
                    environmentId && (environment?.name ?? '不可用的环境'),
                ].filter(Boolean).join(' / ')}　<Link to="?view=units">查看全部部署单元</Link></p>}
                <Table<DeploymentUnit> rowKey="id" dataSource={filteredUnits} pagination={{pageSize: 10, showSizeChanger: false}} scroll={{x: 1000}} columns={[
                    {title: '名称', dataIndex: 'name'}, {title: '标识', dataIndex: 'slug'},
                    {title: '组件', dataIndex: 'componentId', render: value => data.components.find(item => item.id === value)?.name ?? '—'},
                    {title: '环境', dataIndex: 'environmentId', render: value => data.environments.find(item => item.id === value)?.name ?? '—'},
                    {title: '系统', dataIndex: 'targetOS', render: value => label(catalog.systems, value)},
                    {title: '架构', dataIndex: 'targetArch', render: value => label(catalog.architectures, value)},
                    {title: '运行方式', dataIndex: 'mode', render: value => label(catalog.modes, value)},
                    {title: '制品', dataIndex: 'artifactId', render: value => <Tag>{value ? '已选择' : '未选择'}</Tag>},
                    {title: '操作', render: (_, row) => actions('units', row)},
                ]}/>
            </section>}
            {view === 'grants' && <ProjectPlanServiceGrantsPanel configuration={data} onClose={closeSection}/>}
            {view === 'rollouts' && <ProjectRolloutsPanel configuration={data} onClose={closeSection} onOpenPlan={openPlan}/>}
            {view === 'schedules' && <ProjectPlanSchedulesPanel configuration={data} onClose={closeSection} onOpenPlan={openPlan}/>}
            {view === 'webhooks' && <ProjectPlanWebhooksPanel configuration={data} onClose={closeSection}/>}
            {(view === 'sources' || view === 'builds') && <ProjectSourcesPanel key={view + (params.get('sourceId') ?? '')} projectId={id} components={data.components} onClose={closeSection}
                buildsView={view === 'builds'} sourceId={params.get('sourceId') ?? undefined} onSelectSource={sourceId=>navigate('builds',{sourceId})}/>}
            {view === 'artifacts' && <ProjectArtifactsPanel projectId={id} components={data.components} onClose={closeSection}/>}
            {view === 'versions' && <ProjectVersionsPanel projectId={id} components={data.components} onClose={closeSection}/>}
            {view === 'releases' && <ProjectReleasesWorkspace configuration={data}/>}
            {view === 'targets' && unit && <ProjectTargetsPanel key={unit.id} projectId={id} unit={unit} onClose={closeSection}/>}
            {view === 'runtime' && unit && <UnitRuntimePanel key={unit.id} projectId={id} unit={unit} onClose={closeSection}/>}
            {view === 'unit-artifact' && unit && <UnitArtifactPanel key={unit.id} projectId={id} unit={unit} onClose={closeSection}/>}
            {(view === 'secrets' || view === 'external') && <ProjectSecretsPanel key={view} projectId={id} mode={view} ownerCanView={ownerCanView} onClose={closeSection}/>}
            {view === 'variables' && environment && <EnvironmentVariablesPanel key={environment.id} projectId={id} environment={environment} onClose={closeSection}/>}
            {view === 'environment-access' && environment && <EnvironmentAccessPanel key={environment.id} projectId={id} environment={environment} onClose={closeSection}/>}
            {view === 'members' && <ProjectMembersPanel projectId={id} onClose={closeSection}/>}
            </ProjectPanelHost.Provider>}
        </div>
        {deleting && deleting.locationKey === location.key && <Modal title={'删除'+titles[deleting.kind]+'「'+deleting.row.name+'」？'} open confirmLoading={busy}
            onCancel={() => !busy && setDeleting(undefined)} cancelButtonProps={{disabled:busy}} okText="删除" okButtonProps={{danger:true,disabled:rowReadOnly(deleting.kind,deleting.row)}}
            onOk={() => mutate(() => projectReleaseApi.deleteConfiguration(id, deleting.kind, deleting.row.id, deleting.row.version))}>
            {error && <Alert type="error" title={error}/>}
            {deleting.kind === 'units' ? '删除前需解除发布计划对该部署单元的引用。远端已部署的应用会继续运行。' : '删除前需解除部署单元或发布计划对此配置的引用。'}
        </Modal>}
        <Modal title={editor ? `${editor.row ? '编辑' : '新建'}${titles[editor.kind]}` : ''} open={editor?.locationKey === location.key} confirmLoading={busy}
            onCancel={() => {if (!busy) setEditor(undefined);}} mask={{closable: !busy}} closable={!busy} cancelButtonProps={{disabled: busy}} okButtonProps={{disabled: readOnly}} onOk={save}>
            {error && <Alert type="error" title={error} style={{marginBottom: 12}}/>}
            <Form form={form} layout="vertical" disabled={busy || readOnly} onValuesChange={changed => {
                if ('componentId' in changed || 'targetOS' in changed) form.setFieldValue('mode', undefined);
                if ('targetArch' in changed && changed.targetArch!=='amd64' && form.getFieldValue('mode')==='windows-container') form.setFieldValue('mode', undefined);
                if ('kind' in changed) form.setFieldValue('runtime', changed.kind === 'static' ? 'static' : form.getFieldValue('runtime') === 'static' ? 'custom' : form.getFieldValue('runtime'));
            }}>
                <Form.Item name="name" label="名称" rules={[{required: true, whitespace: true, max: 120}]}><Input maxLength={120}/></Form.Item>
                <Form.Item name="slug" label="标识" extra="同一项目内唯一，2–63 位，以小写字母开头，可包含数字与连字符。" rules={[{required: true}, {pattern: /^[a-z][a-z0-9-]{1,62}$/, message: '请输入有效标识'}]}><Input maxLength={63}/></Form.Item>
                {editor?.kind === 'components' && <>
                    <Form.Item name="kind" label="应用类型" rules={[{required: true}]}><Select options={catalog.kinds}/></Form.Item>
                    <Form.Item name="runtime" label="技术栈" rules={[{required: true}]}><Select options={catalog.runtimes.filter(option => watchedKind === 'static' ? option.value === 'static' : option.value !== 'static')}/></Form.Item>
                </>}
                {editor?.kind === 'environments' && <Form.Item name="tier" label="环境分类" rules={[{required: true}]}><Select options={catalog.tiers}/></Form.Item>}
                {editor?.kind === 'units' && <>
                    {(editor.row as DeploymentUnit | undefined)?.runtimeConfigured && <Alert type="warning" title="已有运行配置。更换组件、环境、系统、架构或运行方式前，请先清除运行配置。" style={{marginBottom: 12}}/>}
                    {(editor.row as DeploymentUnit | undefined)?.artifactId && <Alert type="warning" title="已选择固定制品。更换组件、环境、系统、架构或运行方式前，请先解除制品引用。" style={{marginBottom: 12}}/>}
                    <Form.Item name="componentId" label="组件" rules={[{required: true}]}><Select options={data.components.map(item => ({value: item.id, label: item.name}))}/></Form.Item>
                    <Form.Item name="environmentId" label="环境" rules={[{required: true}]}><Select options={data.environments.map(item => ({value: item.id, label: item.name, disabled: !canConfigure(item.id)}))}/></Form.Item>
                    <Form.Item name="targetOS" label="目标系统" rules={[{required: true}]}><Select options={catalog.systems}/></Form.Item>
                    <Form.Item name="targetArch" label="目标架构" rules={[{required: true}]}><Select options={catalog.architectures}/></Form.Item>
                    <Form.Item name="mode" label="运行方式" extra="根据组件类型、技术栈和目标系统筛选。保存定义不会执行远端操作。" rules={[{required: true}]}><Select options={availableModes} disabled={!component} placeholder="选择运行方式"/></Form.Item>
                </>}
                <Form.Item name="description" label="说明" rules={[{max: 2000}]}><Input.TextArea rows={3} maxLength={2000}/></Form.Item>
            </Form>
        </Modal>
    </section>;
}
