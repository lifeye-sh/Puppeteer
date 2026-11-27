import ProjectWorkspacePanel from './ProjectWorkspacePanel';
import {useState} from 'react';
import {useQuery, useQueryClient} from '@tanstack/react-query';
import {Alert, Button, Descriptions, Drawer, Form, Input, Popconfirm, Select, Space, Spin, Table, Tag, Typography} from 'antd';
import {useBackendRuntime} from '@/hook/BackendRuntimeContext';
import {projectReleaseApi, type ProjectArtifact, type ProjectComponent, type ReleaseVersion} from '@/api/project-release-api';
import ArtifactPlatformReport from './ArtifactPlatformReport';

export default function ProjectVersionsPanel({projectId, components, onClose}: {projectId: string; components: ProjectComponent[]; onClose: () => void}) {
    const {account} = useBackendRuntime();
    const client = useQueryClient();
    const key = ['project-release-versions', account.id, projectId];
    const query = useQuery({queryKey: key, queryFn: () => projectReleaseApi.versions(projectId), retry: false, refetchInterval: 15000});
    const artifacts = useQuery({queryKey: ['project-release-artifacts', account.id, projectId], queryFn: () => projectReleaseApi.artifacts(projectId), retry: false, refetchInterval: 15000});
    const [selected, setSelected] = useState<string>();
    const detail = useQuery({queryKey: [...key, selected], queryFn: () => projectReleaseApi.version(projectId, selected!), enabled: !!selected, retry: false, refetchInterval: 15000});
    const [creating, setCreating] = useState(false);
    const [busy, setBusy] = useState(false);
    const [error, setError] = useState('');
    const [form] = Form.useForm<{name: string; description: string; artifactIds: string[]}>();
    const watchedIds: string[] = Form.useWatch('artifactIds', form) ?? [];
    const readOnly = !query.data?.canEdit || !!query.error;
    const componentName = (id: string) => components.find(c => c.id === id)?.name ?? id;
    const candidates = artifacts.data?.items.filter(a => a.contentAvailable && a.platformReport?.status !== 'conflict') ?? [];
    const chosen = candidates.filter(a => watchedIds.includes(a.id));
    const tuple = (a: ProjectArtifact) => `${a.componentId}/${a.targetOS}/${a.targetArch}`;
    const refresh = () => Promise.all([
        client.invalidateQueries({queryKey: key}),
        client.invalidateQueries({queryKey: ['project-release-artifacts', account.id, projectId]}),
        client.invalidateQueries({queryKey: ['project-release-unit-artifact', account.id, projectId]}),
        client.invalidateQueries({queryKey: ['project-release-configuration', account.id, projectId]}),
        client.invalidateQueries({queryKey: ['project-release-projects', account.id]}),
    ]);
    const create = async () => {
        const values = await form.validateFields();
        if (readOnly || busy || artifacts.error) return;
        const items = candidates.filter(a => values.artifactIds.includes(a.id));
        if (items.length !== values.artifactIds.length) {setError('部分制品已不可用，请刷新后重新选择。'); return;}
        setBusy(true); setError('');
        try {
            const result = await projectReleaseApi.createVersion(projectId, {name: values.name, description: values.description ?? '', items: items.map(a => ({artifactId: a.id, sha256: a.sha256}))});
            setCreating(false); form.resetFields(); setSelected(result.id);
            await refresh();
        } catch (cause) {setError((cause as Error).message); await refresh();} finally {setBusy(false);}
    };
    const remove = async (v: ReleaseVersion) => {
        setBusy(true); setError('');
        try {
            await projectReleaseApi.deleteVersion(projectId, v.id);
            if (selected === v.id) setSelected(undefined);
            await refresh();
        } catch (cause) {setError((cause as Error).message);} finally {setBusy(false);}
    };
    const artifactColumns = [
        {title: '组件', dataIndex: 'componentId', render: componentName},
        {title: '平台', render: (_: unknown, a: ProjectArtifact) => `${a.targetOS} / ${a.targetArch}`},
        {title: '制品版本', dataIndex: 'version'},
        {title: '文件头', render: (_: unknown, a: ProjectArtifact) => <ArtifactPlatformReport report={a.platformReport}/>},
        {title: '内容', render: (_: unknown, a: ProjectArtifact) => <Tag color={a.contentAvailable ? undefined : 'red'}>{a.contentAvailable ? '已存储' : '缺失'}</Tag>},
    ];
    return <ProjectWorkspacePanel title="版本组合" open size={1000} onClose={onClose} closable={!busy} maskClosable={!busy}>
        <Alert type="info" showIcon title="固定多个组件及平台的制品，保存后不可修改。" description="每个组件的同一系统和架构只能选择一个制品。创建时重新校验内容与文件头；不会修改部署单元或执行发布。"/>
        {(error || query.error || artifacts.error) && <Alert style={{marginBlock: 12}} type="error" title={error || query.error?.message || artifacts.error?.message}/>}
        <Space style={{marginBlock: 16}} wrap>
            <Button type="primary" disabled={readOnly || busy || creating || !candidates.length || !!artifacts.error || (query.data?.items.length ?? 0) >= (query.data?.maxCount ?? 100)} onClick={() => {setError(''); form.resetFields(); setCreating(true);}}>创建版本组合</Button>
            <Button loading={query.isFetching} disabled={busy} onClick={() => void refresh()}>刷新</Button>
            <Typography.Text type="secondary">{query.data?.items.length ?? 0} / {query.data?.maxCount ?? 100} 个组合</Typography.Text>
        </Space>
        {!candidates.length && !artifacts.isPending && <Typography.Paragraph type="secondary">请先在项目制品中上传内容可用且无已知平台冲突的 ZIP。</Typography.Paragraph>}
        {creating && <Form form={form} layout="vertical" disabled={busy || readOnly} onFinish={() => void create()}>
            <Form.Item name="name" label="组合版本" extra="项目内唯一，保存后不可修改。" rules={[{required: true}, {pattern: /^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$/, message: '使用 1–64 位字母、数字、点、下划线或连字符，以字母或数字开头'}]}><Input maxLength={64} placeholder="例如 1.0.0-rc1"/></Form.Item>
            <Form.Item name="description" label="说明" rules={[{max: 2000}]}><Input.TextArea maxLength={2000} rows={2}/></Form.Item>
            <Form.Item name="artifactIds" label="固定制品" extra="最多 32 个条目，ZIP 总计不超过 128 MiB，展开总计不超过 256 MiB。无原生证据或需复核不代表可部署。" rules={[{required: true, type: 'array', min: 1, max: query.data?.maxItems ?? 32}, {validator: (_, ids: string[] | undefined) => {const rows = candidates.filter(a => ids?.includes(a.id)); return new Set(rows.map(tuple)).size === rows.length ? Promise.resolve() : Promise.reject(new Error('同一组件及平台只能选择一个制品'));}}]}>
                <Select mode="multiple" optionFilterProp="label" placeholder="选择组件的各平台制品" options={candidates.map(a => ({value: a.id, label: `${componentName(a.componentId)} · ${a.targetOS}/${a.targetArch} · ${a.version}`, disabled: !watchedIds.includes(a.id) && chosen.some(c => tuple(c) === tuple(a))}))}/>
            </Form.Item>
            {chosen.length > 0 && <Table<ProjectArtifact> size="small" rowKey="id" dataSource={chosen} columns={artifactColumns} pagination={false} scroll={{x: 650}}/>}
            <Space style={{marginBlock: 16}}><Button type="primary" htmlType="submit" loading={busy} disabled={readOnly || !!artifacts.error}>保存组合</Button><Button disabled={busy} onClick={() => setCreating(false)}>取消创建</Button></Space>
        </Form>}
        {query.isPending ? <Spin/> : <Table<ReleaseVersion> rowKey="id" dataSource={query.data?.items ?? []} pagination={{pageSize: 10, showSizeChanger: false}} scroll={{x: 700}} columns={[
            {title: '组合版本', dataIndex: 'name'}, {title: '条目', dataIndex: 'itemCount'}, {title: '计划引用', dataIndex: 'referenceCount'},
            {title: '组合摘要', dataIndex: 'manifestSha256', render: value => <Typography.Text code>{value.slice(0, 16)}</Typography.Text>},
            {title: '创建时间', dataIndex: 'createdAt', render: value => new Date(value).toLocaleString()},
            {title: '操作', render: (_, v) => <Space><Button onClick={() => {setError(''); setSelected(v.id);}}>详情</Button><Popconfirm title={`删除版本组合 ${v.name}？`} description="删除组合会释放它的制品引用，不会删除制品文件或更改部署单元。" onConfirm={() => remove(v)}><Button danger disabled={readOnly || busy || v.referenceCount > 0} title={v.referenceCount > 0 ? '请先删除引用此组合的计划定义' : undefined}>删除</Button></Popconfirm></Space>},
        ]}/>}
        <Drawer title="版本组合详情" open={!!selected} size={850} onClose={() => setSelected(undefined)}>
            {detail.isPending ? <Spin/> : detail.error ? <Alert type="error" title={detail.error.message}/> : detail.data && <>
                <Descriptions column={1} items={[
                    {key: 'name', label: '组合版本', children: detail.data.name},
                    {key: 'id', label: '固定 ID', children: detail.data.id},
                    {key: 'sha', label: '组合 SHA-256', children: <Typography.Text copyable style={{wordBreak: 'break-all'}}>{detail.data.manifestSha256}</Typography.Text>},
                    {key: 'description', label: '说明', children: detail.data.description || '—'},
                ]}/>
                <Alert style={{marginBlock: 12}} type="info" title="版本组合固定各制品的 ID 和摘要，下表显示当前的制品状态和文件头报告。在部署单元选择此组合并创建计划后，可在计划详情查看该运行方式支持的检查和执行操作。"/>
                <Table<ProjectArtifact> rowKey="id" dataSource={detail.data.artifacts} columns={artifactColumns} scroll={{x: 650}} pagination={{pageSize: 8, showSizeChanger: false}} expandable={{expandedRowRender: a => <><Typography.Paragraph>制品 ID：{a.id}</Typography.Paragraph><Typography.Paragraph copyable style={{wordBreak: 'break-all'}}>SHA-256：{a.sha256}</Typography.Paragraph><ArtifactPlatformReport report={a.platformReport} detailed/></>}}/>
            </>}
        </Drawer>
    </ProjectWorkspacePanel>;
}
