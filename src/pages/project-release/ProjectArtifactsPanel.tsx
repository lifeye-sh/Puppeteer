import ProjectWorkspacePanel from './ProjectWorkspacePanel';
import {useRef, useState} from 'react';
import {useQuery, useQueryClient} from '@tanstack/react-query';
import {Alert, Button, Form, Input, InputNumber, Popconfirm, Select, Space, Spin, Table, Tag, Typography} from 'antd';
import {useBackendRuntime} from '@/hook/BackendRuntimeContext';
import {projectReleaseApi, type ArtifactInput, type ProjectArtifact, type ProjectComponent} from '@/api/project-release-api';
import ArtifactPlatformReport from './ArtifactPlatformReport';

const size = (bytes: number) => bytes < 1024 ? `${bytes} B` : bytes < 1048576 ? `${(bytes / 1024).toFixed(2)} KiB` : `${(bytes / 1048576).toFixed(2)} MiB`;
export default function ProjectArtifactsPanel({projectId, components, onClose}: {projectId: string; components: ProjectComponent[]; onClose: () => void}) {
    const {account, capabilities} = useBackendRuntime();
    const client = useQueryClient();
    const key = ['project-release-artifacts', account.id, projectId];
    const query = useQuery({queryKey: key, queryFn: () => projectReleaseApi.artifacts(projectId), retry: false, refetchInterval: 15000});
    const [file, setFile] = useState<File>();
    const fileInput = useRef<HTMLInputElement>(null);
    const [busy, setBusy] = useState(false);
    const [error, setError] = useState('');
    const [form] = Form.useForm<ArtifactInput>();
    const [retention, setRetention] = useState<{count: number; version: number}>();
    const readOnly = !query.data?.canEdit || !!query.error;
    const refresh = () => Promise.all([
        client.invalidateQueries({queryKey: key}),
        client.invalidateQueries({queryKey: ['project-release-configuration', account.id, projectId]}),
        client.invalidateQueries({queryKey: ['project-release-projects', account.id]}),
        client.invalidateQueries({queryKey: ['project-release-unit-artifact', account.id, projectId]}),
        client.invalidateQueries({queryKey: ['project-release-versions', account.id, projectId]}),
    ]);
    const operate = async (operation: () => Promise<unknown>) => {
        setBusy(true); setError('');
        try {await operation();} catch (cause) {setError((cause as Error).message);}
        finally {await refresh(); setBusy(false);}
    };
    const upload = async () => {
        if (readOnly || busy) return;
        const values = await form.validateFields();
        if (!file) {setError('请选择 ZIP 文件'); return;}
        if (!file.name.toLowerCase().endsWith('.zip') || !file.size || file.size > (query.data?.maxFileBytes ?? 0)) {setError('请选择不超过 32 MiB 的 ZIP 文件'); return;}
        await operate(async () => {
            if (!crypto.subtle) throw new Error('浏览器需要 HTTPS 或本机访问才能计算文件摘要');
            const digest = await crypto.subtle.digest('SHA-256', await file.arrayBuffer());
            const sha256 = Array.from(new Uint8Array(digest), b => b.toString(16).padStart(2, '0')).join('');
            await projectReleaseApi.uploadArtifact(projectId, {...values, sha256}, file);
            setFile(undefined); if (fileInput.current) fileInput.current.value = ''; form.setFieldValue('version', '');
        });
    };
    return <ProjectWorkspacePanel title="项目制品" open size={1000} onClose={() => {if (!busy) onClose();}} closable={!busy} maskClosable={!busy}>
        <Alert type="info" showIcon title={capabilities.features['projects.artifact-inspection']?.state === 'available' ? '上传已打包的 ZIP 制品。系统会检查 PE/ELF 头并阻断明确的平台冲突；这不代表程序可在目标资产运行。' : '上传已打包的 ZIP 制品。系统与架构由你声明；当前后端尚未开放文件头识别。'}/>
        <Typography.Paragraph style={{marginTop: 12}} type="secondary">单包最多 32 MiB，解压总量最多 128 MiB、2000 个条目。上传后可在部署单元中选择固定制品。</Typography.Paragraph>
        {error && <Alert type="error" title={error} style={{marginBottom: 12}}/>}
        {query.isPending ? <Spin/> : query.error || !query.data ? <Alert type="error" title={query.error?.message ?? '无法读取制品'}/> : <>
            <Typography.Paragraph>已用 {size(query.data.usedBytes)} / {size(query.data.maxBytes)} · {query.data.items.length} / {query.data.maxCount} 个制品</Typography.Paragraph>
            {query.data.keepCount !== undefined && <Typography.Paragraph>自动清理{query.data.keepCount ? `已开启，每个组件的每种系统和架构保留最新 ${query.data.keepCount} 个制品，另保留所有在用制品。` : '已关闭。'}</Typography.Paragraph>}
            {query.data.canSetRetention && <Space style={{marginBottom: 12}} wrap>
                <label htmlFor="artifact-keep-count">每组保留数量（0 为关闭）</label>
                <InputNumber id="artifact-keep-count" min={0} max={query.data.maxCount} precision={0} disabled={busy} value={retention?.count ?? query.data.keepCount} onChange={count => setRetention(typeof count === 'number' ? {count, version: query.data!.projectVersion} : undefined)}/>
                <Popconfirm title="保存制品保留策略？" description={retention?.count ? '保存时和后续上传或导入时，将永久删除超出数量且未被引用的旧制品。' : '保存后停止自动清理。'} onConfirm={() => retention && operate(async () => {
                    try { await projectReleaseApi.setArtifactRetention(projectId, retention.version, retention.count); }
                    finally { setRetention(undefined); }
                })}>
                    <Button disabled={busy || !retention || retention.count === query.data.keepCount}>保存策略</Button>
                </Popconfirm>
            </Space>}
            {query.data.canEdit && <Form form={form} layout="vertical" disabled={busy || readOnly} initialValues={{targetOS: 'linux', targetArch: 'amd64'}} onFinish={upload}>
                <Space wrap align="start">
                    <Form.Item name="componentId" label="所属组件" rules={[{required: true, message: '请选择组件'}]}><Select style={{width: 220}} options={components.map(c => ({value: c.id, label: c.name}))}/></Form.Item>
                    <Form.Item name="version" label="制品版本" rules={[{required: true}, {pattern: /^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$/, message: '使用字母、数字、点、下划线或连字符'}]}><Input maxLength={64} placeholder="例如 1.0.0"/></Form.Item>
                    <Form.Item name="targetOS" label="声明系统" rules={[{required: true}]}><Select style={{width: 120}} options={[{value: 'linux', label: 'Linux'}, {value: 'windows', label: 'Windows'}]}/></Form.Item>
                    <Form.Item name="targetArch" label="声明架构" rules={[{required: true}]}><Select style={{width: 100}} options={[{value: 'amd64', label: 'amd64'}, {value: 'arm64', label: 'arm64'}]}/></Form.Item>
                </Space>
                <Form.Item label="ZIP 文件"><input ref={fileInput} aria-label="ZIP 文件" type="file" accept=".zip,application/zip" disabled={busy || readOnly} onChange={e => {setFile(e.target.files?.[0]); setError('');}}/></Form.Item>
                <Button type="primary" htmlType="submit" loading={busy} disabled={readOnly || !components.length || (!query.data.keepCount && query.data.items.length >= query.data.maxCount)}>上传制品</Button>
                {!components.length && <Typography.Paragraph>请先创建组件。</Typography.Paragraph>}
            </Form>}
            <Table<ProjectArtifact> style={{marginTop: 16}} rowKey="id" dataSource={query.data.items} pagination={{pageSize: 10, showSizeChanger: false}} scroll={{x: 850}} columns={[
                {title: '版本 / 文件', render: (_, a) => <><strong>{a.version}</strong><br/>{a.filename}</>},
                {title: '组件', dataIndex: 'componentId', render: id => components.find(c => c.id === id)?.name ?? id},
                {title: '声明平台', render: (_, a) => `${a.targetOS} / ${a.targetArch}`},
                {title: '头部检查', render: (_, a) => <ArtifactPlatformReport report={a.platformReport}/>},
                {title: '大小', dataIndex: 'size', render: size},
                {title: '内容', render: (_, a) => <Tag color={a.contentAvailable ? 'green' : 'orange'}>{a.contentAvailable ? '可下载' : '内容缺失'}</Tag>},
                {title: '引用数', dataIndex: 'referenceCount', render: count => `${count} 个`},
                {title: '操作', render: (_, a) => <Space>
                    {capabilities.features['projects.artifact-inspection']?.state === 'available' && <Button disabled={busy || readOnly || !a.contentAvailable} onClick={() => operate(() => projectReleaseApi.inspectArtifact(projectId, a.id))}>重新检查</Button>}
                    <Button disabled={busy || !a.contentAvailable} onClick={() => operate(() => projectReleaseApi.downloadArtifact(projectId, a))}>下载</Button>
                    <Popconfirm title={`删除制品 ${a.version}？`} description="文件内容也会删除，无法撤销。" onConfirm={() => !readOnly && operate(() => projectReleaseApi.deleteArtifact(projectId, a.id))}>
                        <Button danger disabled={busy || readOnly || a.referenceCount > 0} title={a.referenceCount > 0 ? '请先解除部署单元引用或删除引用此制品的版本组合' : undefined}>删除</Button>
                    </Popconfirm>
                </Space>},
            ]} expandable={{expandedRowRender: a => <><Typography.Paragraph copyable={{text: a.sha256}}>SHA-256：{a.sha256}</Typography.Paragraph><Typography.Text>解压大小 {size(a.expandedSize)} · {a.entryCount} 个条目 · 上传于 {new Date(a.createdAt).toLocaleString()}</Typography.Text><ArtifactPlatformReport report={a.platformReport} detailed/></>}}/>
            {query.data.items.some(a => !a.contentAvailable) && <Alert type="warning" title="部分制品内容缺失。仅控制面恢复不包含制品文件；请使用完整备份恢复内容，或解除部署单元及版本组合引用后删除记录、重新上传。"/>}
        </>}
        <Button style={{marginTop: 12}} loading={query.isFetching} disabled={busy} onClick={() => void refresh()}>刷新制品</Button>
    </ProjectWorkspacePanel>;
}
