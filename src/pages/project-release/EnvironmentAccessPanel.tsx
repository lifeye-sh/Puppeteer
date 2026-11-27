import ProjectWorkspacePanel from './ProjectWorkspacePanel';
import {useState} from 'react';
import {useQuery, useQueryClient} from '@tanstack/react-query';
import {Alert, Button, Form, Select, Space, Spin, Switch, Tag, Typography} from 'antd';
import {useBackendRuntime} from '@/hook/BackendRuntimeContext';
import {projectReleaseApi, type EnvironmentPolicy, type ProjectEnvironment} from '@/api/project-release-api';

const actions = [{key: 'configure', label: '配置环境'}, {key: 'deploy', label: '发起发布'}, {key: 'approve', label: '审批发布'}, {key: 'operate', label: '运维操作'}, {key:'prepare',label:'准备主机共享组件'}] as const;
export default function EnvironmentAccessPanel({projectId, environment, onClose}: {projectId: string; environment: ProjectEnvironment; onClose: () => void}) {
    const {account} = useBackendRuntime();
    const client = useQueryClient();
    const key = ['project-release-environment-access', account.id, projectId, environment.id];
    const query = useQuery({queryKey: key, queryFn: () => projectReleaseApi.environmentAccess(projectId, environment.id), retry: false, refetchInterval: 15000});
    const members = useQuery({queryKey: ['project-release-members', account.id, projectId], queryFn: () => projectReleaseApi.members(projectId), enabled: !!query.data?.canEdit, retry: false});
    const [form] = Form.useForm<EnvironmentPolicy>();
    const [version, setVersion] = useState<number>();
    const [busy, setBusy] = useState(false);
    const [error, setError] = useState('');
    const readOnly = !query.data?.canEdit || !!query.error || !!members.error;
    const begin = () => {
        if (!query.data || !members.data) return;
        form.setFieldsValue({prepare:[],...(query.data.policy ?? {configure: members.data.items.filter(m => m.role === 'maintainer' && m.enabled).map(m => m.userId), deploy: [], approve: [], operate: [], requireApproval: environment.tier === 'production'})});
        setVersion(query.data.version); setError('');
    };
    const save = async (reset: boolean) => {
        if (readOnly || !query.data) return;
        const policy = reset ? null : await form.validateFields();
        if (!reset && environment.tier === 'production' && policy) policy.requireApproval = true;
        setBusy(true); setError('');
        try {
            await projectReleaseApi.saveEnvironmentAccess(projectId, environment.id, version ?? query.data.version, policy);
            setVersion(undefined);
            await client.invalidateQueries({predicate: q => typeof q.queryKey[0] === 'string' && q.queryKey[0].startsWith('project-release-')});
        } catch (cause) {setError((cause as Error).message); await query.refetch();}
        finally {setBusy(false);}
    };
    return <ProjectWorkspacePanel title={environment.name+' · 环境权限'} open size={650} onClose={() => {if (!busy) onClose();}} closable={!busy} maskClosable={!busy}>
        <Typography.Paragraph>项目所有者管理授权。配置、发布和运维授权仅适用于当前维护者；查看者可以被指定为审批人。移除成员或降级角色后，相应授权立即失效。</Typography.Paragraph>
        <Alert type="info" title="生产环境始终要求审批。审批绑定固定计划摘要；保存策略会使旧计划失效。发布和运维执行随对应能力开放。"/>
        {(error || query.error || members.error) && <Alert style={{marginBlock: 12}} type="error" title={error || (query.error ?? members.error)?.message}/>}
        {query.isPending ? <Spin/> : query.data && <>
            <Typography.Paragraph style={{marginTop: 12}}>我的权限：{actions.map(a => <Tag key={a.key} color={query.data[a.key] ? 'green' : 'default'}>{a.label}：{query.data[a.key] ? '允许' : '未授权'}</Tag>)}</Typography.Paragraph>
            <Typography.Paragraph>审批要求：{query.data.requireApproval ? '需要审批' : '无需审批'}。{query.data.policy ? '使用独立环境策略。' : '使用默认策略：维护者可配置，发布、审批与运维仅所有者可执行。'}</Typography.Paragraph>
            {version === undefined ? <Button disabled={readOnly || members.isPending || busy} onClick={begin}>编辑授权</Button> : <Form form={form} layout="vertical" disabled={busy || readOnly}>
                {actions.map(a => <Form.Item key={a.key} name={a.key} label={a.label}><Select mode="multiple" options={members.data?.items.filter(m => m.enabled && (a.key === 'approve' || m.role === 'maintainer')).map(m => ({value: m.userId, label: m.username}))} placeholder="未选择成员时仅项目所有者可执行"/></Form.Item>)}
                <Form.Item name="requireApproval" label="发布需要审批" valuePropName="checked"><Switch disabled={busy || readOnly || environment.tier === 'production'}/></Form.Item>
                <Space><Button type="primary" loading={busy} disabled={readOnly} onClick={() => void save(false)}>保存策略</Button><Button disabled={busy} onClick={() => setVersion(undefined)}>取消编辑</Button></Space>
            </Form>}
        </>}
    </ProjectWorkspacePanel>;
}
