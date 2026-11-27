import ProjectWorkspacePanel from './ProjectWorkspacePanel';
import {useState} from 'react';
import {useQuery} from '@tanstack/react-query';
import {Alert, Button, Descriptions, Form, Input, Space, Spin, Table, Tag, Typography} from 'antd';
import {projectReleaseApi, type PlanServiceGrant, type PlanServiceGrantInput, type ProjectConfiguration} from '@/api/project-release-api';
import {baseUrl} from '@/api/core/requests';
import {useBackendRuntime} from '@/hook/BackendRuntimeContext';
import Modal from '@/pages/backend/BackendFormModal';
import PromotionSourceFields from './PromotionSourceFields';

export default function ProjectPlanServiceGrantsPanel({configuration, onClose}: {configuration: ProjectConfiguration; onClose: () => void}) {
    const {account} = useBackendRuntime();
    const projectId = configuration.project.id;
    const grants = useQuery({queryKey: ['project-release-plan-service-grants', account.id, projectId], queryFn: () => projectReleaseApi.planServiceGrants(projectId), retry: false, refetchInterval: 15000});
    const readable = !!grants.data && !grants.error;
    const canManage = readable && !!grants.data?.canManage;
    const canCreate = canManage && !configuration.project.archived;
    const plans = useQuery({queryKey: ['project-release-plans', account.id, projectId], queryFn: () => projectReleaseApi.plans(projectId), enabled: readable, retry: false});
    const [creating, setCreating] = useState(false);
    const [revoking, setRevoking] = useState<PlanServiceGrant>();
    const [detailsId, setDetailsId] = useState('');
    const [busy, setBusy] = useState(false);
    const [error, setError] = useState('');
    const [form] = Form.useForm<PlanServiceGrantInput>();
    const items = grants.data?.items ?? [];
    const activeCount = items.filter(grant => grant.enabled).length;
    const details = items.find(grant => grant.id === detailsId);
    const unitName = (id: string) => (configuration.units.find(unit => unit.id === id)?.name ?? id) || '已删除';
    const planName = (id: string) => (plans.data?.items.find(plan => plan.id === id)?.name ?? id) || '已删除';
    const ready = canCreate && activeCount < 32 && !!plans.data && !plans.error;
    const closeEditor = () => {setCreating(false); setRevoking(undefined); setError(''); form.resetFields();};
    const refresh = () => Promise.all([grants.refetch(), plans.refetch()]);
    const mutate = async (operation: () => Promise<PlanServiceGrant>) => {
        if (!canManage || busy) return;
        setBusy(true); setError('');
        try {
            const grant = await operation();
            if (creating) setDetailsId(grant.id);
            closeEditor();
        } catch (cause) {setError((cause as Error).message);}
        finally {await grants.refetch(); setBusy(false);}
    };
    return <ProjectWorkspacePanel open title="服务客户端授权" size={960} onClose={() => {if (!busy) onClose();}} closable={!busy} maskClosable={!busy}>
        <Typography.Paragraph>允许指定 OAuth 客户端从固定的来源计划申请生产晋级草案。调用时会重新核验来源回执和授权，草案仍需经过生产审批。</Typography.Paragraph>
        <Space wrap style={{marginBottom: 16}}>
            <Button type="primary" disabled={!canCreate || busy || activeCount >= 32} onClick={() => {closeEditor(); setCreating(true);}}>新建授权</Button>
            <Button loading={grants.isFetching} onClick={() => void (readable ? refresh() : grants.refetch())}>刷新授权</Button>
            {readable && <Typography.Text type="secondary">有效授权 {activeCount}/32</Typography.Text>}
        </Space>
        {grants.isPending ? <Spin/> : !readable ? <Alert type="error" title={grants.error?.message ?? '无法读取服务客户端授权'}/> :
            <Table<PlanServiceGrant> rowKey="id" size="small" dataSource={items} pagination={{pageSize: 10, showSizeChanger: false}} scroll={{x: 800}} columns={[
                {title: '授权名称', dataIndex: 'name'},
                {title: '客户端 ID', dataIndex: 'clientId', render: id => id ? <Typography.Text copyable>{id}</Typography.Text> : '已删除'},
                {title: '来源计划', render: (_, grant) => planName(grant.sourcePlanId)},
                {title: '生产部署单元', render: (_, grant) => unitName(grant.unitId)},
                {title: '状态', render: (_, grant) => <Tag color={grant.enabled ? 'green' : 'default'}>{grant.enabled ? '已启用' : '已撤销'}</Tag>},
                {title: '操作', render: (_, grant) => <Space><Button size="small" onClick={() => setDetailsId(grant.id)}>授权详情</Button>
                    {grant.enabled && <Button size="small" danger disabled={!canManage || busy} onClick={() => {setError(''); setRevoking(grant);}}>撤销授权</Button>}</Space>},
            ]}/>}
        <Modal title="新建服务客户端授权" open={creating && canCreate} confirmLoading={busy} onCancel={closeEditor} mask={{closable: !busy}} closable={!busy}
            cancelButtonProps={{disabled: busy}} okButtonProps={{disabled: !ready}} okText="保存授权"
            onOk={async () => {
                if (!ready) return;
                const input = await form.validateFields();
                await mutate(() => projectReleaseApi.createPlanServiceGrant(projectId, {...input, name: input.name.trim(), clientId: input.clientId.trim().toLowerCase()}));
            }}>
            {(error || plans.error || activeCount >= 32) && <Alert type="error" title={error || plans.error?.message || '已达到 32 个有效授权的上限'}/>}
            <Form form={form} layout="vertical" disabled={busy}>
                <Form.Item name="name" label="授权名称" rules={[{required: true, whitespace: true, message: '请输入授权名称'}]}><Input maxLength={64}/></Form.Item>
                <Form.Item name="clientId" label="OAuth 客户端 ID" extra="向客户端管理员获取已启用的客户端 UUID。客户端须支持 client_credentials 并允许 service 作用域。"
                    rules={[{required: true, message: '请输入客户端 ID'}, {transform: (value: string) => value?.trim(), pattern: /^[0-9a-f]{8}(?:-[0-9a-f]{4}){3}-[0-9a-f]{12}$/i, message: '请输入 UUID 格式的客户端 ID'}]}>
                    <Input placeholder="xxxxxxxx-xxxx-xxxx-xxxx-xxxxxxxxxxxx" autoComplete="off" spellCheck={false}/>
                </Form.Item>
                <PromotionSourceFields configuration={configuration} plans={plans.data?.items ?? []} loading={plans.isFetching}/>
            </Form>
        </Modal>
        <Modal title={`撤销授权「${revoking?.name ?? ''}」？`} open={!!revoking && canManage} okText="确认撤销" okButtonProps={{danger: true}}
            confirmLoading={busy} cancelButtonProps={{disabled: busy}} closable={!busy} mask={{closable: !busy}} onCancel={closeEditor}
            onOk={() => revoking && mutate(() => projectReleaseApi.revokePlanServiceGrant(projectId, revoking))}>
            {error && <Alert type="error" title={error}/>}
            <Typography.Paragraph>撤销后，该客户端将无法通过此授权申请生产草案。</Typography.Paragraph>
        </Modal>
        <Modal title={`授权详情 · ${details?.name ?? ''}`} open={!!details && readable} footer={null} onCancel={() => setDetailsId('')}>
            {details && readable && <>
                <Descriptions column={1} size="small" items={[
                    {key: 'client', label: 'OAuth 客户端 ID', children: details.clientId || '已删除'},
                    {key: 'source', label: '来源计划', children: <Space wrap>{planName(details.sourcePlanId)}{details.sourcePlanId && <Typography.Text code copyable>{details.sourcePlanId}</Typography.Text>}</Space>},
                    {key: 'unit', label: '生产部署单元', children: <Space wrap>{unitName(details.unitId)}{details.unitId && <Typography.Text code copyable>{details.unitId}</Typography.Text>}</Space>},
                    {key: 'enabled', label: '授权状态', children: details.enabled ? '已启用' : '已撤销'},
                    {key: 'createdAt', label: '授权时间', children: new Date(details.createdAt).toLocaleString()},
                ]}/>
                {details.enabled && <>
                    <Typography.Paragraph style={{marginTop: 12}}>授权绑定客户端 ID。轮换客户端密钥后，请重新获取访问令牌。停用客户端或移除 service 作用域会阻止调用。</Typography.Paragraph>
                    <Typography.Title level={5}>从 CI 申请草案</Typography.Title>
                    <Typography.Paragraph>使用该客户端的凭据，从本实例 OIDC 发现文档的 token_endpoint 获取访问令牌。使用 client_secret_basic 认证，表单参数为 grant_type=client_credentials 和 scope=service。</Typography.Paragraph>
                    <Descriptions column={1} size="small" items={[
                        {key: 'uri', label: 'POST 地址', children: <Typography.Text copyable>{new URL(`${baseUrl()}/project-service-grants/${encodeURIComponent(details.id)}/drafts`, window.location.origin).href}</Typography.Text>},
                        {key: 'auth', label: '请求头', children: <Typography.Text code>Authorization: Bearer &lt;access_token&gt;</Typography.Text>},
                        {key: 'body', label: 'application/json 请求体', children: <Typography.Text code>{'{"idempotencyKey":"<本次请求的小写 UUID>"}'}</Typography.Text>},
                    ]}/>
                    <Typography.Paragraph>使用服务端 HTTP 客户端发送请求，省略 Origin 和 Cookie。重试时沿用同一 UUID，成功响应中的 planId 标识草案，replayed 表示本次是否命中已有结果。</Typography.Paragraph>
                </>}
            </>}
        </Modal>
    </ProjectWorkspacePanel>;
}
