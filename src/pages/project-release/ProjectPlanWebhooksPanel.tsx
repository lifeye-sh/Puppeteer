import {useState} from 'react';
import {useQuery} from '@tanstack/react-query';
import {Alert, Button, Descriptions, Form, Input, Select, Space, Spin, Table, Tag, Typography} from 'antd';
import Modal from '@/pages/backend/BackendFormModal';
import {useBackendRuntime} from '@/hook/BackendRuntimeContext';
import PromotionSourceFields from './PromotionSourceFields';
import ProjectSecretGenerationDialog from './ProjectSecretGenerationDialog';
import ProjectWorkspacePanel from './ProjectWorkspacePanel';
import {baseUrl} from '@/api/core/requests';
import {projectReleaseApi, type PlanWebhook, type PlanWebhookInput, type ProjectConfiguration} from '@/api/project-release-api';

function DeliveryInstructions({hook}: {hook: PlanWebhook}) {
    const endpoint = new URL(`${baseUrl()}/project-hooks/${encodeURIComponent(hook.id)}/deliver`, window.location.origin).href;
    return <Descriptions column={1} size="small" items={[
        {key: 'url', label: 'POST 地址', children: <Typography.Text copyable>{endpoint}</Typography.Text>},
        {key: 'body', label: 'application/json 请求体', children: <Typography.Text code copyable>{'{"event":"promote"}'}</Typography.Text>},
        {key: 'delivery', label: 'X-NT-Delivery', children: '每次投递生成一个小写 UUID。重试同一投递时沿用原 UUID。'},
        {key: 'timestamp', label: 'X-NT-Timestamp', children: '当前 Unix 时间戳（秒），与服务端时间最多相差 300 秒。'},
        {key: 'signature', label: 'X-NT-Signature', children: '使用规则绑定的密钥版本计算 HMAC-SHA256。在 64 位小写十六进制摘要前加上 sha256=。'},
        {key: 'input', label: '签名原文', children: <div>下面四行使用 UTF-8 编码，每行以 LF 换行符结束，再拼接实际发送的请求体字节。尖括号内替换为对应请求头的值。
            <pre>{`pdr-plan-v1\n${hook.id}\n<X-NT-Delivery>\n<X-NT-Timestamp>`}</pre></div>},
        {key: 'sender', label: '发送端', children: '使用服务端 HTTP 客户端，仅发送上述业务请求头与 Content-Type。请求中携带 Origin、Cookie 或 Authorization 会被拒绝。'},
    ]}/>;
}

export default function ProjectPlanWebhooksPanel({configuration, onClose}: {configuration: ProjectConfiguration; onClose: () => void}) {
    const {account} = useBackendRuntime();
    const projectId = configuration.project.id;
    const hooks = useQuery({queryKey: ['project-release-plan-webhooks', account.id, projectId], queryFn: () => projectReleaseApi.planWebhooks(projectId), retry: false, refetchInterval: 15000});
    const readable = !!hooks.data && !hooks.error;
    const writable = readable && hooks.data?.canManage;
    const canCreate = writable && !configuration.project.archived;
    const plans = useQuery({queryKey: ['project-release-plans', account.id, projectId], queryFn: () => projectReleaseApi.plans(projectId), enabled: readable, retry: false});
    const secrets = useQuery({queryKey: ['project-release-secrets', account.id, projectId], queryFn: () => projectReleaseApi.secrets(projectId), enabled: readable, retry: false});
    const [creating, setCreating] = useState(false);
    const [generationName, setGenerationName] = useState<string>();
    const [disabling, setDisabling] = useState<PlanWebhook>();
    const [detailsId, setDetailsId] = useState('');
    const [busy, setBusy] = useState(false);
    const [error, setError] = useState('');
    const [form] = Form.useForm<PlanWebhookInput>();
    const secretId = Form.useWatch('secretId', form);
    const units = configuration.units;
    const projectPlans = plans.data?.items ?? [];
    const projectSecrets = secrets.data?.items ?? [];
    const signingSecrets = projectSecrets.filter(s => !s.purpose || s.purpose === 'legacy' || s.purpose === 'webhook');
    const versions = signingSecrets.find(secret => secret.id === secretId)?.versions ?? [];
    const canGenerate = !!(canCreate && secrets.data?.canEdit && secrets.data.supportsGeneration && !secrets.error);
    const rules = hooks.data?.items ?? [];
    const details = rules.find(rule => rule.id === detailsId);
    const atLimit = rules.filter(rule => rule.enabled).length >= 32;
    const lookupError = plans.error ?? secrets.error;
    const ready = !!canCreate && !!plans.data && !!secrets.data && !lookupError && !atLimit;
    const closeEditor = () => {setCreating(false); setGenerationName(undefined); setDisabling(undefined); form.resetFields(); setError('');};
    const refresh = () => Promise.all([hooks.refetch(), plans.refetch(), secrets.refetch()]);
    const submit = async (operation: () => Promise<PlanWebhook>) => {
        if (!writable || busy) return;
        setBusy(true); setError('');
        try {
            const result = await operation();
            if (creating) setDetailsId(result.id);
            closeEditor();
        } catch (cause) {setError((cause as Error).message);}
        finally {await hooks.refetch(); setBusy(false);}
    };
    return <ProjectWorkspacePanel open title="发布计划 Webhook" size={900} onClose={() => {if (!busy) onClose();}} closable={!busy} maskClosable={!busy}>
        <Typography.Paragraph>外部系统可以请求创建生产晋级草案。投递时会核对来源计划的成功回执，部署仍需在发布中心审批并执行。</Typography.Paragraph>
        <Space style={{marginBottom: 16}}>
            <Button type="primary" disabled={!canCreate || busy || atLimit} onClick={() => {closeEditor(); setCreating(true);}}>新建 Webhook</Button>
            <Button loading={hooks.isFetching} onClick={() => void (readable ? refresh() : hooks.refetch())}>刷新</Button>
            {atLimit && <Typography.Text type="secondary">已启用 32 条规则，请先禁用旧规则。</Typography.Text>}
        </Space>
        {hooks.isPending ? <Spin/> : !readable ? <Alert type="error" title={hooks.error?.message ?? '无法读取 Webhook'}/> :
            <Table<PlanWebhook> rowKey="id" size="small" dataSource={rules} pagination={{pageSize: 10, showSizeChanger: false}} columns={[
                {title: '名称', dataIndex: 'name'},
                {title: '生产部署单元', render: (_, hook) => (units.find(unit => unit.id === hook.unitId)?.name ?? hook.unitId) || '已删除'},
                {title: '来源计划', render: (_, hook) => (projectPlans.find(plan => plan.id === hook.sourcePlanId)?.name ?? hook.sourcePlanId) || '已删除'},
                {title: '签名密钥', render: (_, hook) => `${(projectSecrets.find(secret => secret.id === hook.secretId)?.name ?? hook.secretId) || '已删除'} · v${hook.secretVersion}`},
                {title: '状态', render: (_, hook) => <Tag color={hook.enabled ? 'green' : 'default'}>{hook.enabled ? '已启用' : '已禁用'}</Tag>},
                {title: '操作', render: (_, hook) => <Space><Button size="small" onClick={() => setDetailsId(hook.id)}>接入说明</Button>
                    {hook.enabled && <Button size="small" danger disabled={!writable || busy} onClick={() => {setError(''); setDisabling(hook);}}>禁用</Button>}</Space>},
            ]}/>}
        <Modal title="新建 Webhook" open={creating && !!canCreate && !(generationName && canGenerate)} onCancel={closeEditor} confirmLoading={busy}
            mask={{closable: !busy}} closable={!busy} cancelButtonProps={{disabled: busy}} okButtonProps={{disabled: !ready}}
            onOk={async () => {
                if (!ready) return;
                const input = await form.validateFields();
                await submit(() => projectReleaseApi.createPlanWebhook(projectId, {...input, name: input.name.trim()}));
            }}>
            {(error || lookupError || atLimit) && <Alert type="error" title={error || lookupError?.message || '已达到启用规则上限'}/>}
            <Form form={form} layout="vertical" disabled={busy}>
                <Form.Item name="name" label="规则名称" rules={[{required: true, whitespace: true, message: '请输入规则名称'}]}><Input maxLength={64}/></Form.Item>
                <PromotionSourceFields configuration={configuration} plans={projectPlans} loading={plans.isFetching}/>
                <Form.Item name="secretId" label="项目签名密钥" rules={[{required: true, message: '请选择签名密钥'}]} extra={canGenerate
                    ? <Button type="link" style={{padding:0}} disabled={busy || projectSecrets.length >= 100}
                        onClick={() => {
                            let name = 'HOOK_SIGNING_KEY';
                            for (let n=2; projectSecrets.some(s => s.name === name); n++) name='HOOK_SIGNING_KEY_'+n;
                            setGenerationName(name);
                        }}>生成并使用新密钥</Button>
                    : '可选择已有签名密钥。请项目所有者管理签名密钥版本。'}>
                    <Select loading={secrets.isFetching} placeholder="选择已保存的签名密钥" options={signingSecrets.map(secret => ({label: secret.name, value: secret.id}))}
                        onChange={(id: string) => form.setFieldValue('secretVersion', signingSecrets.find(secret => secret.id === id)?.version)}/>
                </Form.Item>
                <Form.Item name="secretVersion" label="固定密钥版本" rules={[{required: true, message: '请选择密钥版本'}]} extra="更换密钥时，用新版本创建规则，切换发送端地址后禁用旧规则。">
                    <Select disabled={!secretId} placeholder="选择版本" options={versions.map(value => ({label: `v${value}`, value}))}/>
                </Form.Item>
            </Form>
        </Modal>
        {creating && canGenerate && generationName && <ProjectSecretGenerationDialog projectId={projectId} webhookName={generationName}
            onClose={() => setGenerationName(undefined)} onComplete={secret => {
                form.setFieldsValue({secretId:secret.id, secretVersion:secret.version});
                setGenerationName(undefined);
            }}/>}
        <Modal title={`禁用 ${disabling?.name ?? 'Webhook'}？`} open={!!disabling && !!writable} okText="禁用规则" confirmLoading={busy}
            okButtonProps={{danger: true}} cancelButtonProps={{disabled: busy}} closable={!busy} mask={{closable: !busy}} onCancel={closeEditor}
            onOk={() => disabling && submit(() => projectReleaseApi.disablePlanWebhook(projectId, disabling))}>
            {error && <Alert type="error" title={error}/>}
            <Typography.Paragraph>禁用后，该地址将停止接受投递。</Typography.Paragraph>
        </Modal>
        <Modal title={`接入说明 · ${details?.name ?? ''}`} open={!!details && readable} footer={null} onCancel={() => setDetailsId('')}>
            {details && readable && <DeliveryInstructions hook={details}/>}
        </Modal>
    </ProjectWorkspacePanel>;
}
