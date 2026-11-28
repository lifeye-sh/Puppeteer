import ProjectWorkspacePanel from './ProjectWorkspacePanel';
import {useState} from 'react';
import {useQuery, useQueryClient} from '@tanstack/react-query';
import {Alert, Button, Form, Input, Popconfirm, Select, Space, Spin, Table, Typography} from 'antd';
import Modal from '@/pages/backend/BackendFormModal';
import {useBackendRuntime} from '@/hook/BackendRuntimeContext';
import {projectReleaseApi, type EnvironmentVariable, type EnvironmentVariables, type ProjectEnvironment} from '@/api/project-release-api';

type Values = EnvironmentVariable & {kind: 'plain' | 'secret'};
export default function EnvironmentVariablesPanel({projectId, environment, onClose}: {projectId: string; environment: ProjectEnvironment; onClose: () => void}) {
    const {account} = useBackendRuntime();
    const client = useQueryClient();
    const key = ['project-release-variables', account.id, projectId, environment.id];
    const query = useQuery({queryKey: key, queryFn: () => projectReleaseApi.variables(projectId, environment.id), retry: false, refetchInterval: 15000});
    const secrets = useQuery({queryKey: ['project-release-secrets', account.id, projectId], queryFn: () => projectReleaseApi.secrets(projectId), retry: false, refetchInterval: 15000});
    const [editor, setEditor] = useState<{snapshot: EnvironmentVariables; original?: string}>();
    const [removal, setRemoval] = useState<{name: string; snapshot: EnvironmentVariables}>();
    const [busy, setBusy] = useState(false);
    const [error, setError] = useState('');
    const [form] = Form.useForm<Values>();
    const kind = Form.useWatch('kind', form);
    const secretId = Form.useWatch('secretId', form);
    const readOnly = !query.data?.canEdit || !!query.error || !!secrets.error;
    const refresh = () => Promise.all([
        client.invalidateQueries({queryKey: key}),
        client.invalidateQueries({queryKey: ['project-release-secrets', account.id, projectId]}),
        client.invalidateQueries({queryKey: ['project-release-configuration', account.id, projectId]}),
        client.invalidateQueries({queryKey: ['project-release-projects', account.id]}),
    ]);
    const mutate = async (items: EnvironmentVariable[], version: number) => {
        setBusy(true); setError('');
        try {await projectReleaseApi.saveVariables(projectId, environment.id, items, version); setEditor(undefined); form.resetFields();}
        catch (cause) {setError((cause as Error).message);}
        finally {await refresh(); setBusy(false);}
    };
    const open = (row?: EnvironmentVariable) => {
        if (!query.data) return;
        setError(''); form.resetFields(); form.setFieldsValue(row ? {...row, kind: row.secretId ? 'secret' : 'plain'} : {kind: 'plain', value: ''});
        setEditor({snapshot: query.data, original: row?.name});
    };
    return <ProjectWorkspacePanel title={`${environment.name} · 环境变量`} open size={900} onClose={() => {if (!busy) onClose();}} closable={!busy} maskClosable={!busy}>
        <Alert type="info" showIcon title="普通值对项目成员可见，敏感信息请使用密钥引用。保存配置尚不会下发到资产。"/>
        <Typography.Paragraph type="secondary" style={{marginTop: 12}}>变量名统一使用大写字母、数字和下划线，兼容 Linux 与 Windows。每环境最多 100 个变量；值原样保存，不展开脚本或其他变量。</Typography.Paragraph>
        {error && <Alert type="error" title={error} style={{marginBottom: 12}}/>}
        <Space style={{marginBottom: 12}}><Button type="primary" disabled={readOnly || busy || (query.data?.items.length ?? 0) >= 100} onClick={() => open()}>添加变量</Button><Button loading={query.isFetching} onClick={() => void refresh()}>刷新变量</Button></Space>
        {query.isPending || secrets.isPending ? <Spin/> : query.error || secrets.error || !query.data ? <Alert type="error" title={(query.error ?? secrets.error)?.message ?? '无法读取变量'}/> :
            <Table<EnvironmentVariable> rowKey="name" dataSource={query.data.items} pagination={{pageSize: 10, showSizeChanger: false}} columns={[
                {title: '变量名', dataIndex: 'name'},
                {title: '类型', render: (_, row) => row.secretId ? '密钥引用' : '普通值'},
                {title: '值 / 引用', ellipsis: true, render: (_, row) => row.secretId ? `${secrets.data?.items.find(s => s.id === row.secretId)?.name ?? '密钥'} · v${row.secretVersion}` : row.value === '' ? '（空字符串）' : row.value},
                {title: '操作', render: (_, row) => <Space><Button disabled={readOnly || busy} onClick={() => open(row)}>编辑变量</Button>
                    <Popconfirm title={`移除变量 ${row.name}？`} onOpenChange={visible => {if (visible && query.data) setRemoval({name: row.name, snapshot: query.data});}}
                        onConfirm={() => !readOnly && removal?.name === row.name && mutate(removal.snapshot.items.filter(v => v.name !== row.name), removal.snapshot.version)}>
                        <Button danger disabled={readOnly || busy}>移除变量</Button>
                    </Popconfirm></Space>},
            ]}/>}
        <Modal title={editor?.original ? '编辑变量' : '添加变量'} open={!!editor} confirmLoading={busy}
            onCancel={() => {if (!busy) {setEditor(undefined); form.resetFields();}}} mask={{closable: !busy}} closable={!busy} cancelButtonProps={{disabled: busy}} okButtonProps={{disabled: readOnly}}
            onOk={async () => {
                if (!editor || readOnly) return;
                const values = await form.validateFields();
                const item: EnvironmentVariable = values.kind === 'plain' ? {name: values.name, value: values.value ?? ''} : {name: values.name, secretId: values.secretId, secretVersion: values.secretVersion};
                await mutate([...editor.snapshot.items.filter(v => v.name !== editor.original), item], editor.snapshot.version);
            }}>
            {error && <Alert type="error" title={error} style={{marginBottom: 12}}/>}
            <Form form={form} layout="vertical" disabled={busy || readOnly} onValuesChange={changed => {if ('secretId' in changed) form.setFieldValue('secretVersion', undefined);}}>
                <Form.Item name="name" label="变量名" rules={[{required: true}, {pattern: /^[A-Z_][A-Z0-9_]{0,127}$/, message: '使用大写字母、数字和下划线，不能以数字开头'}, {validator: (_, value) => editor?.snapshot.items.some(v => v.name === value && v.name !== editor.original) ? Promise.reject(new Error('变量名已存在')) : Promise.resolve()}]}><Input maxLength={128}/></Form.Item>
                <Form.Item name="kind" label="变量类型"><Select options={[{value: 'plain', label: '普通值'}, {value: 'secret', label: '密钥引用'}]}/></Form.Item>
                {kind === 'secret' ? <>
                    <Form.Item name="secretId" label="项目密钥" rules={[{required: true}]} extra="没有可选项时，请项目所有者生成应用密钥或接入外部凭据。"><Select options={secrets.data?.items.filter(s => s.purpose !== 'webhook').map(s => ({value: s.id, label: s.name}))}/></Form.Item>
                    <Form.Item name="secretVersion" label="固定版本" rules={[{required: true}]}><Select options={secrets.data?.items.find(s => s.id === secretId)?.versions.map(version => ({value: version, label: `v${version}`}))}/></Form.Item>
                </> : <Form.Item name="value" label="普通值" extra="允许空字符串，最多 4 KiB。" rules={[{validator: (_, value: string) => new TextEncoder().encode(value ?? '').length <= 4096 ? Promise.resolve() : Promise.reject(new Error('普通值超过 4 KiB'))}]}><Input.TextArea rows={3} spellCheck={false}/></Form.Item>}
            </Form>
        </Modal>
    </ProjectWorkspacePanel>;
}
