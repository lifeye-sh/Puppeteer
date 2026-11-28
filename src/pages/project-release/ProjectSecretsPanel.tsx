import {useState} from 'react';
import {useQuery, useQueryClient} from '@tanstack/react-query';
import {Alert, Button, Form, Input, Popconfirm, Space, Spin, Table, Typography} from 'antd';
import Modal from '@/pages/backend/BackendFormModal';
import {useBackendRuntime} from '@/hook/BackendRuntimeContext';
import {projectReleaseApi, type ProjectSecret} from '@/api/project-release-api';
import ProjectSecretGenerationDialog, {secretNameRule} from './ProjectSecretGenerationDialog';
import ProjectWorkspacePanel from './ProjectWorkspacePanel';
import ProjectSecretReferences from './ProjectSecretReferences';

type Props = {projectId: string; mode?: 'secrets' | 'external'; ownerCanView?: boolean; onClose: () => void};
const labels = {internal: '应用内部使用', webhook: 'Webhook 签名', external: '外部服务令牌', legacy: '已有凭据'};

export default function ProjectSecretsPanel({projectId, mode='secrets', ownerCanView, onClose}: Props) {
    const {account} = useBackendRuntime();
    const client = useQueryClient();
    const key = ['project-release-secrets', account.id, projectId];
    const query = useQuery({queryKey:key, queryFn:() => projectReleaseApi.secrets(projectId), retry:false, refetchInterval:15000});
    const [generation, setGeneration] = useState<{secret?: ProjectSecret}>();
    const [credential, setCredential] = useState<{secret?: ProjectSecret}>();
    const [removal, setRemoval] = useState<ProjectSecret>();
    const [inspecting, setInspecting] = useState<ProjectSecret>();
    const [busy, setBusy] = useState(false);
    const [error, setError] = useState('');
    const [notice, setNotice] = useState('');
    const [form] = Form.useForm<{name:string; value:string}>();
    const external = mode === 'external';
    const readOnly = !query.data?.canEdit || !!query.error;
    const supportsGeneration = !!query.data?.supportsGeneration;
    const canViewReferences = supportsGeneration && !query.error && (ownerCanView ?? query.data?.canEdit);
    const items = query.data?.items ?? [];
    const rows = items.filter(secret => {
        if (!secret.purpose || secret.purpose === 'legacy') return true;
        return external ? secret.purpose === 'external' : secret.purpose !== 'external';
    });
    const refresh = () => Promise.all([
        client.invalidateQueries({queryKey:key}),
        client.invalidateQueries({queryKey:['project-release-configuration', account.id, projectId]}),
        client.invalidateQueries({queryKey:['project-release-projects', account.id]}),
    ]);
    const closeCredential = () => {form.resetFields(); setCredential(undefined);};
    const openCredential = (secret?: ProjectSecret) => {
        form.resetFields(); setNotice(''); setError(''); setCredential({secret});
    };
    const mutate = async (operation: () => Promise<unknown>) => {
        if (busy || readOnly) return;
        setBusy(true); setError(''); setNotice('');
        try {await operation(); closeCredential();}
        catch (cause) {setError((cause as Error).message);}
        finally {form.setFieldValue('value',''); await refresh(); setBusy(false);}
    };
    const openGeneration = (secret?: ProjectSecret) => {setNotice(''); setError(''); setGeneration({secret});};
    return <ProjectWorkspacePanel title={external ? '外部凭据' : '项目密钥'} open size={840}
        onClose={() => {if (!busy) onClose();}} closable={!busy} maskClosable={!busy}>
        <Typography.Paragraph type="secondary">{external
            ? '接入 GitHub、Jenkins 等服务已签发的凭据。项目来源按所选版本访问外部服务。'
            : '系统自动生成密钥。应用按名称和版本引用，Webhook 签名密钥可在生成时复制给发送端。'}</Typography.Paragraph>
        {!external && query.data && !supportsGeneration && <Alert type="warning" showIcon title="当前后端尚未支持自动生成密钥。升级后端后可创建和轮换。"/>}
        <Space style={{marginBlock:12}} wrap>
            <Button type="primary" disabled={readOnly || busy || items.length >= 100 || (!external && !supportsGeneration)}
                onClick={() => external ? openCredential() : openGeneration()}>{external ? '接入外部凭据' : '生成项目密钥'}</Button>
            <Button loading={query.isFetching} onClick={() => void refresh()}>刷新</Button>
        </Space>
        {error && !credential && <Alert type="error" title={error}/>}
        {notice && <Alert type="success" title={notice}/>}
        {query.isPending ? <Spin/> : query.error || !query.data ? <Alert type="error" title={query.error?.message ?? '读取失败'}/> :
            <Table<ProjectSecret> rowKey="id" dataSource={rows} pagination={{pageSize:10,showSizeChanger:false}} columns={[
                {title:'名称',dataIndex:'name'},
                {title:'用途',render:(_,secret) => labels[secret.purpose ?? 'legacy']},
                {title:'最新版本',dataIndex:'version',render:v => 'v'+v},
                {title:'操作',render:(_,secret) => <Space wrap>
                    {canViewReferences && <Button onClick={() => setInspecting(secret)}>查看引用</Button>}
                    {external ? <Button disabled={readOnly || busy || secret.version >= 100} onClick={() => openCredential(secret)}>接入新版本</Button>
                        : secret.purpose === 'internal' || secret.purpose === 'webhook'
                            ? <Button disabled={readOnly || busy || !supportsGeneration || secret.version >= 100} onClick={() => openGeneration(secret)}>生成新版本</Button>
                            : <Typography.Text type="secondary">可在外部凭据中更新</Typography.Text>}
                    <Popconfirm title={'删除 '+secret.name+' 的全部版本？'} description="仍被引用的凭据需要先解除引用。"
                        onOpenChange={visible => {if (visible) setRemoval(secret);}}
                        onConfirm={() => removal?.id === secret.id && mutate(() => projectReleaseApi.deleteSecret(projectId, removal))}>
                        <Button danger disabled={readOnly || busy}>删除</Button>
                    </Popconfirm>
                </Space>},
            ]}/>}
        {generation && !readOnly && supportsGeneration && <ProjectSecretGenerationDialog projectId={projectId} secret={generation.secret}
            onClose={() => setGeneration(undefined)} onComplete={secret => {
                setGeneration(undefined); setNotice(secret.name+' · v'+secret.version+' 已生成。');
            }}/>}
        {inspecting && canViewReferences && <Modal open title={'当前引用 · '+inspecting.name}
            onCancel={() => setInspecting(undefined)} footer={null}><ProjectSecretReferences projectId={projectId} secret={inspecting}/></Modal>}
        {external && credential && !readOnly && <Modal open title={credential.secret ? '接入新版本 · '+credential.secret.name : '接入外部凭据'} okText="保存凭据"
            confirmLoading={busy} mask={{closable:!busy}} closable={!busy} cancelButtonProps={{disabled:busy}}
            onCancel={() => {if (!busy) closeCredential();}} onOk={async () => {
                const values = await form.validateFields();
                await mutate(() => {
                    if (credential.secret) return projectReleaseApi.rotateSecret(projectId, credential.secret, values.value);
                    return supportsGeneration
                        ? projectReleaseApi.importExternalCredential(projectId, values.name, values.value)
                        : projectReleaseApi.createSecret(projectId, values.name, values.value);
                });
            }}>
            {error && <Alert type="error" title={error}/>}
            <Form form={form} layout="vertical" disabled={busy} preserve={false}>
                {!credential.secret && <Form.Item name="name" label="凭据名称" rules={[{required:true},secretNameRule]}>
                    <Input maxLength={128} autoComplete="off" placeholder="GITHUB_BUILD_TOKEN"/>
                </Form.Item>}
                <Form.Item name="value" label="服务商已签发的凭据" extra="最多 16 KiB。保存后仅可选择名称和固定版本。"
                    rules={[{required:true,message:'请填写上游服务签发的凭据'}, {validator:(_,value?:string) =>
                        new TextEncoder().encode(value ?? '').length <= 16384 ? Promise.resolve() : Promise.reject(new Error('凭据超过 16 KiB'))}]}>
                    {credential.secret && (!credential.secret.purpose || credential.secret.purpose === 'legacy')
                        ? <Input.TextArea rows={3} autoComplete="off" spellCheck={false}/>
                        : <Input.Password autoComplete="new-password" spellCheck={false}/>}
                </Form.Item>
                {credential.secret && supportsGeneration && <>
                    <Typography.Paragraph>新凭据将保存为 v{credential.secret.version+1}。现有引用继续使用原版本。</Typography.Paragraph>
                    <ProjectSecretReferences projectId={projectId} secret={credential.secret}/>
                </>}
            </Form>
        </Modal>}
    </ProjectWorkspacePanel>;
}
