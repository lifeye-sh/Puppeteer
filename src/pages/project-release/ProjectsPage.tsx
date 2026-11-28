import {useState} from 'react';
import {Link, useNavigate, useSearchParams} from 'react-router-dom';
import {useQuery, useQueryClient} from '@tanstack/react-query';
import {Alert, Button, Descriptions, Dropdown, Form, Input, Select, Space, Table, Tag, Typography} from 'antd';
import Modal from '@/pages/backend/BackendFormModal';
import {projectReleaseApi, projectRoleLabels, type Project, type ProjectInput} from '@/api/project-release-api';
import {useBackendRuntime} from '@/hook/BackendRuntimeContext';

export default function ProjectsPage() {
    const {account, capabilities} = useBackendRuntime();
    const client = useQueryClient();
    const navigate = useNavigate();
    const [params, setParams] = useSearchParams();
    const requestedPage = Number(params.get('page'));
    const page = Number.isSafeInteger(requestedPage) && requestedPage > 0 ? requestedPage : 1;
    const status = ['all', 'archived'].includes(params.get('status') ?? '') ? params.get('status')! : 'active';
    const search = (params.get('q') ?? '').slice(0, 120);
    const filter = (nextPage: number, nextStatus = status, nextSearch = search) => {
        const next = new URLSearchParams();
        if (nextPage > 1) next.set('page', String(nextPage));
        if (nextStatus !== 'active') next.set('status', nextStatus);
        if (nextSearch) next.set('q', nextSearch);
        setParams(next);
    };
    const workspace = capabilities.features['projects.configure']?.state === 'available';
    const releases = workspace && capabilities.features['projects.plans']?.state === 'available';
    const [archiveId, setArchiveId] = useState<string>();
    const [editor, setEditor] = useState<Project | null>();
    const [selectedDetail, setDetail] = useState<Project>();
    const [busy, setBusy] = useState(false);
    const [error, setError] = useState('');
    const [form] = Form.useForm<ProjectInput>();
    const queryKey = ['project-release-projects', account.id];
    const list = useQuery({
        queryKey: [...queryKey, page, status, search],
        queryFn: () => projectReleaseApi.list(page, status, search),
        refetchInterval: 15000,
    });
    const detail = !list.error ? list.data?.items.find(item => item.id === selectedDetail?.id) : undefined;
    const archive = !list.error && list.data?.items.find(item => item.id === archiveId && item.accessRole === 'owner');
    const editorAllowed = !list.error && (editor === null || !!list.data?.items.some(item => item.id === editor?.id && item.accessRole !== 'viewer' && !item.archived));
    const openEditor = (project: Project | null) => {
        setError('');
        form.resetFields();
        form.setFieldsValue(project ?? {name: '', slug: '', description: ''});
        setEditor(project);
    };
    const mutate = async (operation: () => Promise<unknown>) => {
        setBusy(true);
        setError('');
        try {
            await operation();
            setEditor(undefined);
            await client.invalidateQueries({queryKey});
        } catch (cause) {
            setError((cause as Error).message);
        } finally {
            setBusy(false);
        }
    };
    const save = async () => {
        const input = await form.validateFields();
        await mutate(async () => {
            if (editor) await projectReleaseApi.update(editor.id, {...input, version: editor.version});
            else {
                const created = await projectReleaseApi.create(input);
                if (workspace) navigate('/projects/' + created.id);
            }
        });
    };
    return <section className="nt-page">
        <Typography.Title level={2}>我的项目</Typography.Title>
        <Typography.Paragraph type="secondary">查看自己创建或获授权的项目。项目所有者可管理成员、归档及恢复。</Typography.Paragraph>
        {(error || list.error) && <Alert type="error" showIcon title={error || (list.error as Error).message} style={{marginBottom: 16}}/>}
        <Space wrap style={{marginBottom: 16}}>
            <Input.Search key={search} defaultValue={search} aria-label="搜索项目" placeholder="搜索名称、标识或说明" allowClear maxLength={120}
                onSearch={value => filter(1, status, value.trim())} style={{width: 280, maxWidth: '100%'}}/>
            <Select aria-label="项目状态" value={status} style={{width: 120}} options={[
                {value: 'active', label: '使用中'}, {value: 'archived', label: '已归档'}, {value: 'all', label: '全部'},
            ]} onChange={value => filter(1, value)}/>
            <Button type="primary" disabled={busy} onClick={() => openEditor(null)}>新建项目</Button>
            <Button onClick={() => void list.refetch()}>刷新</Button>
        </Space>
        <Table<Project> rowKey="id" loading={list.isFetching} dataSource={list.error ? [] : list.data?.items ?? []}
            locale={{emptyText: search ? '没有匹配的项目' : status === 'archived' ? '暂无归档项目' : '暂无项目，点击“新建项目”开始'}}
            pagination={{current: page, pageSize: 30, total: list.data?.total, showSizeChanger: false, onChange: value => filter(value)}}
            scroll={{x: 780}} columns={[
                {title: '项目', dataIndex: 'name', render: (_, row) => workspace ? <Link to={'/projects/' + row.id}>{row.name}</Link> : <Button type="link" onClick={() => setDetail(row)}>{row.name}</Button>},
                {title: '标识', dataIndex: 'slug'},
                {title: '我的角色', dataIndex: 'accessRole', render: (value: Project['accessRole']) => projectRoleLabels[value]},
                {title: '说明', dataIndex: 'description', ellipsis: true},
                {title: '状态', dataIndex: 'archived', render: value => <Tag color={value ? 'default' : 'green'}>{value ? '已归档' : '使用中'}</Tag>},
                {title: '更新时间', dataIndex: 'updatedAt', render: value => new Date(value).toLocaleString()},
                {title: '操作', render: (_, row) => <Space>
                    {releases && <Link to={'/projects/' + row.id + '?view=releases'}>查看发布</Link>}
                    <Dropdown trigger={['click']} menu={{items: [
                        {key: 'detail', label: '项目资料', onClick: () => setDetail(row)},
                        ...(!row.archived && row.accessRole !== 'viewer' ? [{key: 'edit', label: '编辑项目', onClick: () => openEditor(row)}] : []),
                        ...(row.accessRole === 'owner' ? [{key: 'archive', label: row.archived ? '恢复项目' : '归档项目', onClick: () => {setError(''); setArchiveId(row.id);}}] : []),
                    ]}}><Button disabled={busy} aria-label={row.name + '的更多操作'}>更多</Button></Dropdown>
                </Space>},
            ]}/>
        <Modal title={archive && (archive.archived ? '恢复项目「' : '归档项目「') + archive.name + '」？'} open={!!archive}
            confirmLoading={busy} onCancel={() => {if (!busy) setArchiveId(undefined);}} onOk={() => archive && mutate(async () => {await projectReleaseApi.archive(archive); setArchiveId(undefined);})}>
            {error && <Alert type="error" title={error}/>}
            {archive && (archive.archived ? '恢复后可以继续编辑和发布。' : '归档后保留项目资料和发布记录，所有者可以恢复项目。')}
        </Modal>
        <Modal title={editor ? '编辑项目' : '新建项目'} open={editor !== undefined && editorAllowed} confirmLoading={busy}
            onCancel={() => {if (!busy) setEditor(undefined);}} mask={{closable: !busy}} closable={!busy} cancelButtonProps={{disabled: busy}} onOk={save}>
            {error && <Alert type="error" title={error} style={{marginBottom: 16}}/>}
            <Form form={form} layout="vertical" disabled={busy}>
                <Form.Item name="name" label="项目名称" rules={[{required: true, whitespace: true, max: 120}]}><Input maxLength={120}/></Form.Item>
                <Form.Item name="slug" label="项目标识" extra="2–63 位，以小写字母开头，只包含小写字母、数字和连字符；在自己的项目中唯一。"
                    rules={[{required: true}, {pattern: /^[a-z][a-z0-9-]{1,62}$/, message: '请输入符合规则的项目标识'}]}><Input maxLength={63} placeholder="例如 order-api"/></Form.Item>
                <Form.Item name="description" label="项目说明" rules={[{max: 2000}]}><Input.TextArea rows={4} maxLength={2000} showCount/></Form.Item>
            </Form>
        </Modal>
        <Modal title={detail?.name} open={!!detail} onCancel={() => setDetail(undefined)} footer={null}>
            <Descriptions column={1} items={[
                {key: 'slug', label: '项目标识', children: detail?.slug},
                {key: 'visibility', label: '我的角色', children: detail && projectRoleLabels[detail.accessRole]},
                {key: 'state', label: '状态', children: detail?.archived ? '已归档' : '使用中'},
                {key: 'description', label: '说明', children: <span style={{whiteSpace: 'pre-wrap', overflowWrap: 'anywhere'}}>{detail?.description || '—'}</span>},
                {key: 'created', label: '创建时间', children: detail && new Date(detail.createdAt).toLocaleString()},
            ]}/>
        </Modal>
    </section>;
}
