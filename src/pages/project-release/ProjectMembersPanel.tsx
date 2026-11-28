import ProjectWorkspacePanel from './ProjectWorkspacePanel';
import {useState} from 'react';
import {useQuery, useQueryClient} from '@tanstack/react-query';
import {Alert, Button, Form, Input, Popconfirm, Select, Space, Spin, Table, Tag, Typography} from 'antd';
import {useBackendRuntime} from '@/hook/BackendRuntimeContext';
import {projectReleaseApi, projectRoleLabels, type ProjectMember} from '@/api/project-release-api';

export default function ProjectMembersPanel({projectId, onClose}: {projectId: string; onClose: () => void}) {
    const {account} = useBackendRuntime();
    const client = useQueryClient();
    const [busy, setBusy] = useState(false);
    const [error, setError] = useState('');
    const [form] = Form.useForm<{username: string; role: string}>();
    const key = ['project-release-members', account.id, projectId];
    const query = useQuery({queryKey: key, queryFn: () => projectReleaseApi.members(projectId), retry: false, refetchInterval: 15000});
    const data = query.data;
    const roles = [{value: 'viewer', label: '查看者'}, {value: 'maintainer', label: '维护者'}];
    const refresh = () => Promise.all([
        client.invalidateQueries({queryKey: key}),
        client.invalidateQueries({queryKey: ['project-release-configuration', account.id, projectId]}),
        client.invalidateQueries({queryKey: ['project-release-projects', account.id]}),
    ]);
    const mutate = async (operation: () => Promise<unknown>) => {
        setBusy(true); setError('');
        try {await operation(); return true;} catch (cause) {setError((cause as Error).message); return false;}
        finally {await refresh(); setBusy(false);}
    };
    return <ProjectWorkspacePanel title="项目成员" open size={800} onClose={() => {if (!busy) onClose();}} closable={!busy} maskClosable={!busy}>
        <Alert showIcon type="info" title="你是项目所有者。维护者可编辑项目及配置，查看者只读；成员不能管理其他成员或归档项目。" style={{marginBottom: 16}}/>
        <Typography.Paragraph type="secondary">请填写现有账号的完整用户名。成员仍需由管理员授予项目模块权限；项目成员身份不附带资产授权。当前不支持所有权转移。</Typography.Paragraph>
        <Button onClick={() => void refresh()} loading={query.isFetching} style={{marginBottom: 16}}>刷新成员</Button>
        {error && <Alert type="error" title={error} style={{marginBottom: 16}}/>}
        {query.isPending ? <Spin/> : query.error || !data ? <Alert type="error" title={query.error?.message ?? '无法读取项目成员'}/> : <>
            {data.archived && <Alert type="warning" title="项目已归档，只能移除成员；恢复后可添加成员或调整角色。"/>}
            <Typography.Title level={4}>已授权成员（{data.items.length}/100）</Typography.Title>
            <Table<ProjectMember> rowKey="userId" dataSource={data.items} pagination={{pageSize: 10, showSizeChanger: false}} columns={[
                {title: '账号', dataIndex: 'username'},
                {title: '账号状态', render: (_, member) => <Tag color={member.enabled ? 'green' : 'default'}>{member.enabled ? '启用' : '不可用'}</Tag>},
                {title: '项目角色', render: (_, member) => <Select aria-label={`${member.username} 的项目角色`} value={member.role} options={roles} disabled={busy || data.archived} style={{width: 120}}
                    onChange={role => void mutate(() => projectReleaseApi.updateMember(projectId, member.userId, role, data.version))}/>},
                {title: '操作', render: (_, member) => <Popconfirm title={`移除 ${member.username} 的项目访问权限？`}
                    description={`将撤销${projectRoleLabels[member.role]}权限，保留项目配置。`}
                    onConfirm={() => mutate(() => projectReleaseApi.removeMember(projectId, member.userId, data.version))}>
                    <Button danger disabled={busy}>移除成员</Button>
                </Popconfirm>},
            ]}/>
            {!data.archived && <>
                <Typography.Title level={4}>添加成员</Typography.Title>
                <Form form={form} layout="vertical" initialValues={{role: 'viewer'}} disabled={busy} onFinish={async values => {
                    if (await mutate(() => projectReleaseApi.addMember(projectId, values.username, values.role, data.version))) form.resetFields();
                }}>
                    <Form.Item name="username" label="完整用户名" rules={[{required: true, whitespace: true, max: 255}]}><Input maxLength={255} autoComplete="off"/></Form.Item>
                    <Form.Item name="role" label="项目角色" rules={[{required: true}]}><Select options={roles}/></Form.Item>
                    <Space><Button type="primary" htmlType="submit" loading={busy} disabled={data.items.length >= 100}>添加成员</Button></Space>
                </Form>
            </>}
        </>}
    </ProjectWorkspacePanel>;
}
