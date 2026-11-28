import ProjectWorkspacePanel from './ProjectWorkspacePanel';
import {useState} from 'react';
import {useQuery, useQueryClient} from '@tanstack/react-query';
import {Alert, Button, Descriptions, Popconfirm, Select, Space, Spin, Typography} from 'antd';
import {useBackendRuntime} from '@/hook/BackendRuntimeContext';
import {projectReleaseApi, type DeploymentUnit, type UnitArtifact} from '@/api/project-release-api';
import ArtifactPlatformReport from './ArtifactPlatformReport';

export default function UnitArtifactPanel({projectId, unit, onClose}: {projectId: string; unit: DeploymentUnit; onClose: () => void}) {
    const {account, capabilities} = useBackendRuntime();
    const inspectionAvailable = capabilities.features['projects.artifact-inspection']?.state === 'available';
    const client = useQueryClient();
    const key = ['project-release-unit-artifact', account.id, projectId, unit.id];
    const artifactKey = ['project-release-artifacts', account.id, projectId];
    const query = useQuery({queryKey: key, queryFn: () => projectReleaseApi.unitArtifact(projectId, unit.id), retry: false, refetchInterval: 15000});
    const artifacts = useQuery({queryKey: artifactKey, queryFn: () => projectReleaseApi.artifacts(projectId), retry: false, refetchInterval: 15000});
    const [editing, setEditing] = useState<UnitArtifact>();
    const [selected, setSelected] = useState<string>();
    const [clearVersion, setClearVersion] = useState<number>();
    const [busy, setBusy] = useState(false);
    const [error, setError] = useState('');
    const readOnly = !query.data?.canEdit || !!query.error;
    const refresh = () => Promise.all([
        client.invalidateQueries({queryKey: key}), client.invalidateQueries({queryKey: artifactKey}),
        client.invalidateQueries({queryKey: ['project-release-configuration', account.id, projectId]}),
        client.invalidateQueries({queryKey: ['project-release-projects', account.id]}),
        client.invalidateQueries({queryKey: ['project-release-runtime', account.id, projectId, unit.id]}),
        client.invalidateQueries({queryKey: ['project-release-targets', account.id, projectId, unit.id]}),
    ]);
    const cancel = () => {setEditing(undefined); setSelected(undefined);};
    const mutate = async (operation: () => Promise<unknown>) => {
        setBusy(true); setError('');
        try {await operation(); cancel();} catch (cause) {setError((cause as Error).message);}
        finally {await refresh(); setBusy(false);}
    };
    const data = query.data;
    const snapshot = editing?.unit ?? data?.unit;
    const candidates = artifacts.error ? [] : artifacts.data?.items.filter(a => a.componentId === snapshot?.componentId && a.targetOS === snapshot?.targetOS && a.targetArch === snapshot?.targetArch && a.contentAvailable && a.platformReport?.status !== 'conflict') ?? [];
    const candidate = candidates.find(a => a.id === selected);
    return <ProjectWorkspacePanel title={`${unit.name} · 制品引用`} open size={850} onClose={() => {if (!busy) onClose();}} closable={!busy} maskClosable={!busy}>
        <Alert type="info" showIcon title={inspectionAvailable ? '固定选择一个制品版本，不会部署或启动应用。保存时复验内容摘要及 PE/ELF 头，仍需目标资产预检。' : '固定选择一个制品版本，不会部署或启动应用。当前后端只比较声明平台，仍需目标资产预检。'}/>
        {error && <Alert type="error" title={error} style={{marginTop: 12}}/>}
        {query.isPending ? <Spin/> : query.error || !data ? <Alert type="error" title={query.error?.message ?? '无法读取制品引用'}/> : <>
            <Typography.Paragraph style={{marginTop: 12}}>目标：{data.unit.targetOS} / {data.unit.targetArch} · {data.unit.mode}</Typography.Paragraph>
            <Space wrap style={{marginBottom: 16}}>
                <Button type="primary" disabled={readOnly || busy || !!editing || !!artifacts.error || artifacts.isPending} onClick={() => {setEditing(data); setSelected(data.artifact?.id); setError('');}}>{data.artifact ? '更换制品' : '选择制品'}</Button>
                <Button loading={query.isFetching || artifacts.isFetching} disabled={busy} onClick={() => void refresh()}>刷新引用</Button>
                {data.artifact && <Popconfirm title="解除制品引用？" description="制品文件会保留，远端应用不会改变。" onOpenChange={open => {if (open) setClearVersion(data.unit.version);}}
                    onConfirm={() => !readOnly && clearVersion !== undefined && mutate(() => projectReleaseApi.clearArtifact(projectId, unit.id, clearVersion))}>
                    <Button danger disabled={readOnly || busy || !!editing}>解除引用</Button>
                </Popconfirm>}
            </Space>
            {data.artifact ? <>
                <Descriptions bordered column={1} size="small" items={[
                    {key: 'version', label: '已选择版本', children: data.artifact.version},
                    {key: 'file', label: '文件', children: data.artifact.filename},
                    {key: 'id', label: '制品 ID', children: data.artifact.id},
                    {key: 'hash', label: 'SHA-256', children: <Typography.Text copyable>{data.artifact.sha256}</Typography.Text>},
                ]}/>
                <ArtifactPlatformReport report={data.artifact.platformReport} detailed/>
                {!data.artifact.contentAvailable && <Alert type="warning" title="引用的内容缺失，不能用于部署。请恢复完整备份，或更换/解除引用。" style={{marginTop: 12}}/>}
            </> : <Typography.Paragraph type="secondary">尚未选择制品。</Typography.Paragraph>}
            {artifacts.error && <Alert type="error" title={artifacts.error.message}/>}
            {editing && <div style={{marginTop: 20}}>
                <Typography.Paragraph>仅列出相同组件及声明平台、内容可用且无已知冲突的制品。保存时重新验证 SHA-256 和文件头；未检查、无原生证据或需复核均不代表已通过部署预检。</Typography.Paragraph>
                <Select aria-label="制品版本" style={{width: '100%'}} value={selected} disabled={readOnly || busy || !!artifacts.error} onChange={setSelected} options={candidates.map(a => ({value: a.id, label: `${a.version} · ${a.filename} · ${a.sha256.slice(0, 12)}`}))} placeholder="请先在项目制品中上传匹配的 ZIP"/>
                {candidate && <Typography.Paragraph style={{marginTop: 12}} copyable={{text: candidate.sha256}}>待选择 SHA-256：{candidate.sha256}</Typography.Paragraph>}
                <Space style={{marginTop: 12}}>
                    <Button type="primary" loading={busy} disabled={readOnly || !candidate || !!artifacts.error} onClick={() => candidate && mutate(() => projectReleaseApi.selectArtifact(projectId, unit.id, candidate, editing.unit.version))}>保存引用</Button>
                    <Button disabled={busy} onClick={cancel}>取消编辑</Button>
                </Space>
            </div>}
            <Typography.Paragraph type="secondary" style={{marginTop: 16}}>被引用制品不能删除。更改部署单元的组件、环境、平台或运行方式前，请解除引用。后续上传同标签也不会替换此固定 ID。</Typography.Paragraph>
        </>}
    </ProjectWorkspacePanel>;
}
