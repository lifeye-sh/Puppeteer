import {useRef, useState} from 'react';
import {useQuery, useQueryClient} from '@tanstack/react-query';
import {Alert, Button, Form, Input, InputNumber, Popconfirm, Select, Space, Table, Tag, Typography} from 'antd';
import ProjectWorkspacePanel from './ProjectWorkspacePanel';
import Modal from '@/pages/backend/BackendFormModal';
import workflowTemplate from '../../../backend/internal/platform/projectsource/nt-release.yml?raw';
import ProjectBuildsPanel from './ProjectBuildsPanel';
import {useBackendRuntime} from '@/hook/BackendRuntimeContext';
import {projectReleaseApi, type ProjectComponent, type ProjectBuild, type ProjectSource, type ProjectSourceInput, type SourceImport, type SourceImportInput} from '@/api/project-release-api';

type SourceForm = ProjectSourceInput & {secretChoice?: string};
type ImportForm = {version: string; targetOS: string; targetArch: string; runId: number; artifactId?: number; commitSha?: string; artifactPath?: string; sha256: string};
export default function ProjectSourcesPanel({projectId, components, onClose, buildsView = false, sourceId, onSelectSource}: {
    projectId: string; components: ProjectComponent[]; onClose: () => void;
    buildsView?: boolean; sourceId?: string; onSelectSource?: (id: string) => void;
}) {
    const {account, capabilities} = useBackendRuntime();
    const cache = useQueryClient();
    const key = ['project-release-sources', account.id, projectId];
    const importKey = ['project-release-source-imports', account.id, projectId];
    const query = useQuery({queryKey: key, queryFn: () => projectReleaseApi.sources(projectId), retry: false, refetchInterval: 15000});
    const secrets = useQuery({queryKey: ['project-release-secrets', account.id, projectId], queryFn: () => projectReleaseApi.secrets(projectId), enabled: !buildsView, retry: false});
    const githubBuilds = capabilities.features['projects.github-builds']?.state === 'available';
    const [managedBuild, setManagedBuild] = useState<ProjectBuild>();
    const [creating, setCreating] = useState(false);
    const [building, setBuilding] = useState<ProjectSource>();
    const [importing, setImporting] = useState<ProjectSource>();
    const [selected, setSelected] = useState<string>();
    const [page, setPage] = useState(1);
    const [busy, setBusy] = useState(false);
    const [error, setError] = useState('');
    const [success, setSuccess] = useState('');
    const [form] = Form.useForm<SourceForm>();
    const [importForm] = Form.useForm<ImportForm>();
    const kind = Form.useWatch('kind', form) ?? 'github';
    const pending = useRef<{source: string; payload: string; key: string} | null>(null);
    const history = useQuery({queryKey: [...importKey, selected, page], queryFn: () => projectReleaseApi.sourceImports(projectId, selected!, page), enabled: !!selected, retry: false});
    const readOnly = !query.data?.canEdit || !!query.error;
    const canImport = !!query.data?.canImport && !query.error;
    const refresh = () => Promise.all([cache.invalidateQueries({queryKey: key}), cache.invalidateQueries({queryKey: importKey}), cache.invalidateQueries({queryKey: ['project-release-artifacts', account.id, projectId]})]);
    const mutate = async (fn: () => Promise<unknown>) => {
        setBusy(true); setError(''); setSuccess('');
        try {await fn(); await refresh(); return true;}
        catch (cause) {setError((cause as Error).message); return false;}
        finally {setBusy(false);}
    };
    const create = async () => {
        if (readOnly || busy) return;
        const v = await form.validateFields();
        const [secretId = '', secretVersion = '0'] = (v.secretChoice ?? '').split(':');
        const input: ProjectSourceInput = {name: v.name, componentId: v.componentId, kind: v.kind, endpoint: v.kind === 'github' ? 'https://api.github.com' : v.endpoint,
            repository: v.kind === 'github' ? v.repository : '', job: v.kind === 'jenkins' ? v.job : '', username: v.kind === 'jenkins' ? v.username : '',
            secretId, secretVersion: Number(secretVersion), ...(v.kind === 'github' && v.workflowTag ? {workflowFile: 'nt-release.yml', workflowTag: v.workflowTag} : {})};
        if (await mutate(() => projectReleaseApi.createSource(projectId, input))) {setCreating(false); form.resetFields();}
    };
    const importArtifact = async () => {
        if (!importing || !canImport || busy) return;
        const v = await importForm.validateFields();
        const input: SourceImportInput = {idempotencyKey: '', sourceVersion: importing.version, version: v.version, targetOS: v.targetOS, targetArch: v.targetArch,
            selection: {repository: importing.repository, job: importing.job, runId: v.runId, artifactId: importing.kind === 'github' ? v.artifactId! : 0,
                commitSha: importing.kind === 'github' ? v.commitSha! : '', artifactPath: importing.kind === 'jenkins' ? v.artifactPath! : '', sha256: v.sha256, ...(managedBuild?.workflowSha ? {buildId: managedBuild.id, workflowSha: managedBuild.workflowSha} : {})}};
        const payload = JSON.stringify(input);
        if (!pending.current || pending.current.source !== importing.id || pending.current.payload !== payload) pending.current = {source: importing.id, payload, key: crypto.randomUUID()};
        input.idempotencyKey = pending.current.key;
        const source = importing;
        if (await mutate(async () => {
            const artifact = await projectReleaseApi.importSource(projectId, source.id, input);
            pending.current = null; setSelected(source.id); setPage(1);
            setSuccess('制品 '+artifact.version+' 已导入，可在制品与版本组合中选择。');
        })) {setImporting(undefined); importForm.resetFields();}
    };
    const buildSources = query.data?.items.filter(source => source.kind === 'jenkins' || (githubBuilds && !!source.workflowFile)) ?? [];
    const currentBuild = buildsView ? (sourceId ? buildSources.find(source => source.id === sourceId) : buildSources.length === 1 ? buildSources[0] : undefined) :
        query.data?.items.find(source => source.id === building?.id);
    return <ProjectWorkspacePanel title={buildsView ? '构建记录' : '项目来源与制品导入'} open size={1000} onClose={onClose}>
        {buildsView ? <Space wrap style={{marginBottom:12}}>
            <Select aria-label="构建来源" placeholder="选择构建来源" style={{minWidth:200}} value={currentBuild?.id}
                loading={query.isPending} onChange={onSelectSource} options={buildSources.map(source => ({label:source.name, value:source.id}))}/>
            {!query.isPending && !query.error && !buildSources.length && <Typography.Text type="secondary">请在项目来源中配置可构建的 GitHub 工作流或 Jenkins 任务。</Typography.Text>}
            {!!sourceId && !currentBuild && !query.isPending && !query.error && <Typography.Text type="warning">该构建来源已不可用。</Typography.Text>}
        </Space> : <Alert type="info" showIcon title="从已完成构建导入固定制品"
            description="所有者绑定仓库或 Jenkins 任务及凭据版本，维护者可导入已成功的具体构建。导入后经过同一套 ZIP、平台和配额校验，再创建版本组合与发布计划。"/>}
        {(error || query.error) && <Alert style={{marginBlock: 12}} type="error" title={error || query.error?.message}/>}
        {success && <Alert style={{marginBlock: 12}} type="success" title={success}/>}
        {!buildsView && <><Space style={{marginBlock: 12}}>
            <Button type="primary" disabled={readOnly || busy || (query.data?.items.length ?? 0) >= (query.data?.maxCount ?? 32)}
                onClick={() => {form.resetFields(); form.setFieldsValue({kind: 'github'}); setCreating(true); setError('');}}>添加来源</Button>
            <Button loading={query.isFetching} onClick={() => void refresh()}>刷新</Button>
        </Space>
        <Table<ProjectSource> rowKey="id" dataSource={query.data?.items} loading={query.isPending} pagination={{pageSize: 8}} scroll={{x: 850}} columns={[
            {title: '名称', dataIndex: 'name'}, {title: '组件', render: (_, r) => components.find(c => c.id === r.componentId)?.name ?? r.componentId},
            {title: '来源', render: (_, r) => <><Tag>{r.kind === 'github' ? 'GitHub Actions' : 'Jenkins'}</Tag><span>{r.repository || r.job}</span></>},
            {title: '绑定凭据', render: (_, r) => {
                if (!r.secretId) return '未绑定';
                const credential = secrets.data?.items.find(item => item.id === r.secretId);
                const name = credential?.name ?? (secrets.isPending ? '正在读取名称' : '名称不可用');
                return name+' · v'+r.secretVersion;
            }},
            {title: '状态', render: (_, r) => <Tag color={r.enabled ? 'green' : undefined}>{r.enabled ? '启用' : '停用'}</Tag>},
            {title: '操作', render: (_, r) => <Space>
                <Button disabled={!canImport || !r.enabled || busy} onClick={() => {importForm.resetFields(); importForm.setFieldsValue({targetOS: 'linux', targetArch: 'amd64'}); setManagedBuild(undefined); setImporting(r); setError('');}}>导入构建</Button>
                <Button onClick={() => {setSelected(r.id); setPage(1);}}>历史</Button>
                {(r.kind === 'jenkins' || (githubBuilds && r.workflowFile)) && capabilities.features['projects.builds']?.state === 'available' && <Button onClick={() => onSelectSource ? onSelectSource(r.id) : setBuilding(r)}>构建</Button>}
                <Popconfirm title={r.enabled ? '停用来源？' : '启用来源？'} description="已导入的固定制品仍保留。" onConfirm={() => mutate(() => projectReleaseApi.enableSource(projectId, r, !r.enabled))}>
                    <Button disabled={readOnly || busy}>{r.enabled ? '停用' : '启用'}</Button>
                </Popconfirm>
            </Space>},
        ]}/>
        </>}
        {selected && <>
            <Typography.Title level={5}>导入历史</Typography.Title>
            {history.error && <Alert type="error" title={history.error.message}/>}
            <Table<SourceImport> rowKey="id" loading={history.isPending} dataSource={history.data?.items} scroll={{x: 700}}
                pagination={{current: page, pageSize: 25, total: history.data?.total, showSizeChanger: false, onChange: setPage}} columns={[
                    {title: '构建编号', render: (_, r) => r.selection.runId},
                    {title: 'SHA-256', dataIndex: 'sha256', render: v => <Typography.Text copyable style={{overflowWrap: 'anywhere'}}>{v}</Typography.Text>},
                    {title: '制品', render: (_, r) => r.artifactId ? '已保存' : '已删除，来源记录保留'},
                    {title: '导入时间', dataIndex: 'createdAt', render: v => new Date(v).toLocaleString()},
                ]}/>
        </>}
        <Modal title="添加固定来源" okText="创建" open={creating} onCancel={() => !busy && setCreating(false)} onOk={create} confirmLoading={busy} okButtonProps={{disabled: readOnly}} cancelButtonProps={{disabled: busy}}>
            {error && <Alert type="error" title={error}/>}
            <Form form={form} layout="vertical" disabled={busy || readOnly}>
                <Form.Item name="name" label="名称" rules={[{required: true}, {max: 120}]}><Input maxLength={120}/></Form.Item>
                <Form.Item name="componentId" label="目标组件" rules={[{required: true}]}><Select options={components.map(c => ({value: c.id, label: c.name}))}/></Form.Item>
                <Form.Item name="kind" label="来源类型" rules={[{required: true}]}><Select options={[{value: 'github', label: 'GitHub Actions'}, {value: 'jenkins', label: 'Jenkins'}]}/></Form.Item>
                {kind === 'github' ? <Form.Item name="repository" label="仓库（组织/仓库）" rules={[{required: true}, {pattern: /^[A-Za-z0-9][A-Za-z0-9._-]*\/[A-Za-z0-9][A-Za-z0-9._-]*$/, message: '填写固定仓库名称'}]}><Input placeholder="owner/repository"/></Form.Item> : <>
                    <Form.Item name="endpoint" label="Jenkins 地址" extra="由管理员配置可用地址。" rules={[{required: true}]}><Select options={query.data?.jenkinsEndpoints.map(v => ({value: v, label: v}))}/></Form.Item>
                    <Form.Item name="job" label="任务（含文件夹）" rules={[{required: true}]}><Input placeholder="team/application"/></Form.Item>
                    <Form.Item name="username" label="Jenkins 用户名" rules={[{required: true}]}><Input autoComplete="off"/></Form.Item>
                </>}
                {kind === 'github' && githubBuilds && <Form.Item name="workflowTag" label="构建模板的不可变发布标签（可选）" extra={<span>启用手动构建时，把<a download="nt-release.yml" href={'data:text/yaml;charset=utf-8,'+encodeURIComponent(workflowTemplate)}>工作流模板</a>保存至仓库的 .github/workflows/nt-release.yml，在默认分支登记工作流并以不可变 Release 固定模板版本。所选源码提交的 .next-terminal/build.sh 应将制品写入 dist/。</span>} rules={[{pattern: /^[a-zA-Z0-9][a-zA-Z0-9._-]{0,99}$/, message: '请输入标签名称'}]}><Input placeholder="nt-builder-v1"/></Form.Item>}
                <Form.Item name="secretChoice" label="外部凭据及固定版本" extra="在「项目设置 → 外部凭据」接入上游签发的令牌。轮换后创建使用新版本的来源。" dependencies={['workflowTag']} rules={[({getFieldValue}) => ({required: kind === 'jenkins' || !!getFieldValue('workflowTag'), message: '构建需要绑定访问令牌'})]}>
                    <Select allowClear loading={secrets.isPending} options={secrets.data?.items.filter(s => !s.purpose || s.purpose === 'legacy' || s.purpose === 'external').flatMap(s => s.versions.map(v => ({value: s.id+':'+v, label: s.name+' · v'+v})))}/>
                </Form.Item>
                {secrets.error && <Alert type="error" title={secrets.error.message}/>}
            </Form>
        </Modal>
        <Modal title={'导入构建 · '+(importing?.name ?? '')} okText="导入" open={!!importing} onCancel={() => !busy && setImporting(undefined)} onOk={importArtifact} confirmLoading={busy} okButtonProps={{disabled: !canImport}} cancelButtonProps={{disabled: busy}}>
            {error && <Alert type="error" title={error}/>}
            <Form form={importForm} layout="vertical" disabled={busy || !canImport}>
                <Form.Item name="runId" label={importing?.kind === 'github' ? 'Workflow Run ID' : '构建编号'} rules={[{required: true}]}><InputNumber min={1} max={Number.MAX_SAFE_INTEGER} precision={0} style={{width: '100%'}}/></Form.Item>
                {importing?.kind === 'github' ? <>
                    <Form.Item name="artifactId" label="Artifact ID" rules={[{required: true}]}><InputNumber min={1} max={Number.MAX_SAFE_INTEGER} precision={0} style={{width: '100%'}}/></Form.Item>
                    <Form.Item name="commitSha" label="提交 SHA" rules={[{required: true}, {pattern: /^[0-9a-f]{40}$/, message: '输入完整 40 位小写提交摘要'}]}><Input disabled={!!managedBuild?.workflowSha} maxLength={40}/></Form.Item>
                </> : <Form.Item name="artifactPath" label="归档 ZIP 相对路径" rules={[{required: true}]}><Input placeholder="dist/app.zip"/></Form.Item>}
                <Form.Item name="sha256" label="ZIP 的 SHA-256" rules={[{required: true}, {pattern: /^[0-9a-f]{64}$/, message: '输入完整 64 位小写摘要'}]}><Input maxLength={64}/></Form.Item>
                <Form.Item name="version" label="保存为制品版本" rules={[{required: true}, {pattern: /^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$/}]}><Input maxLength={64}/></Form.Item>
                <Form.Item name="targetOS" label="目标系统" rules={[{required: true}]}><Select options={[{value: 'linux', label: 'Linux'}, {value: 'windows', label: 'Windows'}]}/></Form.Item>
                <Form.Item name="targetArch" label="目标架构" rules={[{required: true}]}><Select options={[{value: 'amd64', label: 'x64'}, {value: 'arm64', label: 'ARM64'}]}/></Form.Item>
            </Form>
        </Modal>
        {currentBuild && <ProjectBuildsPanel key={currentBuild.id} inline={buildsView} projectId={projectId} source={currentBuild} canStart={canImport} onClose={() => setBuilding(undefined)} onImport={run => {setManagedBuild(run); importForm.resetFields(); importForm.setFieldsValue({targetOS: 'linux', targetArch: 'amd64', runId: run.number, commitSha: run.commitSha}); setImporting(currentBuild); setBuilding(undefined);}}/>}
    </ProjectWorkspacePanel>;
}
