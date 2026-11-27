import {useState} from 'react';
import {useQuery} from '@tanstack/react-query';
import {Alert, Button, Collapse, Form, Input, InputNumber, Select, Space, Typography} from 'antd';
import Modal from '@/pages/backend/BackendFormModal';
import {useBackendRuntime} from '@/hook/BackendRuntimeContext';
import {projectReleaseApi, type DeploymentUnit, type RuntimeTemplateInput, type RuntimeTemplatePreview} from '@/api/project-release-api';

export default function RuntimeTemplatePanel({projectId, unit, disabled, onUse}: {projectId: string; unit: DeploymentUnit; disabled: boolean; onUse: (preview: RuntimeTemplatePreview) => void}) {
    const {account, capabilities} = useBackendRuntime();
    const available = capabilities.features['projects.runtime-templates']?.state === 'available';
    const [open, setOpen] = useState(false);
    const [busy, setBusy] = useState(false);
    const [error, setError] = useState('');
    const [preview, setPreview] = useState<RuntimeTemplatePreview>();
    const [reviewInput, setReviewInput] = useState<RuntimeTemplateInput>();
    const [draft, setDraft] = useState('');
    const [pinnedRevision, setPinnedRevision] = useState<number>();
    const versioning = capabilities.features['projects.reviewed-templates']?.state === 'available';
    const [form] = Form.useForm<RuntimeTemplateInput>();
    const query = useQuery({queryKey: ['project-runtime-templates', account.id, projectId, unit.id], queryFn: () => projectReleaseApi.runtimeTemplates(projectId, unit.id), enabled: available && open, retry: false});
    const [selectedId, setSelectedId] = useState<string>();
    const template = query.data?.items.find(item => item.id === selectedId) ?? query.data?.items[0];
    if (!available) return null;
    return <>
        <Button disabled={disabled} onClick={() => {setOpen(true); setSelectedId(undefined); setPreview(undefined); setDraft(''); setPinnedRevision(undefined); setError('');}}>从语言模板填写</Button>
        <Modal title="运行配置模板" open={open} onCancel={() => !busy && setOpen(false)} confirmLoading={busy} okText={preview ? (template?.hosting === 'environment' ? '关闭预览' : '填入配置表单') : '生成预览'} okButtonProps={{disabled: disabled || !template || !query.data?.canEdit || !!query.error}} onOk={async () => {
            if (disabled || !template || !query.data?.canEdit) return;
            if (preview) {if (template.hosting !== 'environment') onUse(preview); setOpen(false); return;}
            try {
                const values = await form.validateFields();
                setBusy(true); setError('');
                const input = {...values, id: template.id, revision: template.revision, unitVersion: query.data.unitVersion, entry: values.entry ?? '', interpreter: values.interpreter ?? '', user: values.user ?? '', port: values.port ?? 0};
                setPreview(await projectReleaseApi.previewRuntimeTemplate(projectId, unit.id, input));
                setReviewInput(input); setPinnedRevision(undefined);
            } catch (cause) {if (cause instanceof Error) setError(cause.message);}
            finally {setBusy(false);}
        }}>
            <Alert type="info" showIcon title="模板生成可修改的配置草稿" description="核对预览后填入运行配置表单，再保存。环境准备要求必须在部署前另行验证。"/>
            {(error || query.error) && <Alert type="error" title={error || query.error?.message}/>}
            {query.isLoading && <Typography.Paragraph>正在读取适用模板…</Typography.Paragraph>}
            {query.data && !template && <Alert type="warning" title="此部署方式尚无内置模板"/>}
            {template && <>
                {query.data && query.data.items.length > 1 ? <Select aria-label="运行配置模板" style={{width:'100%', marginTop:12}} disabled={busy} value={template.id}
                    options={query.data.items.map(item => ({value:item.id,label:`${item.name} · v${item.revision}`}))}
                    onChange={id => {setSelectedId(id); setPreview(undefined); setError(''); form.resetFields();}}/>
                    : <Typography.Paragraph style={{marginTop: 12}}>{template.name} · 模板版本 {template.revision}</Typography.Paragraph>}
                <ul>{template.requirements.map((r, i) => <li key={i}>{r}</li>)}</ul>
                {versioning && !preview && <Collapse size="small" items={[{key:'draft', label:'从 AI 草稿导入参数', children:<Space orientation="vertical" style={{width:'100%'}}>
                    <Input.TextArea aria-label="结构化模板草稿" rows={4} maxLength={8192} value={draft} placeholder='{"directory":"/opt/orders","entry":"app","user":"orders","port":8080}' onChange={e => setDraft(e.target.value)}/>
                    <Button disabled={busy || !draft.trim()} onClick={() => {
                        try {
                            const fields = JSON.parse(draft);
                            if (!fields || Array.isArray(fields) || typeof fields !== 'object' || !Object.keys(fields).length ||
                                Object.entries(fields).some(([key,value]) => key === 'arguments' ? !Array.isArray(value) || value.length > 64 || value.some(v => typeof v !== 'string') : key === 'port' ? typeof value !== 'number' || !Number.isInteger(value) || value < 0 || value > 65535 : !['directory','entry','interpreter','user','group','serviceName','account','scmWorkingDirectory','runtimeConsumerUnit','runtimeConsumerName'].includes(key) || typeof value !== 'string')) {
                                throw new Error('仅接受目录、入口、解释器、账号字符串及整数端口。');
                            }
                            form.resetFields(); form.setFieldsValue(fields); setError(''); setDraft('');
                        } catch (cause) {setError((cause as Error).message);}
                    }}>载入参数供审查</Button>
                </Space>}]}/>}
                {!preview ? <Form form={form} layout="vertical" disabled={busy || disabled}>
                    <Form.Item name="directory" label="发布根目录" rules={[{required: true, whitespace: true}]}><Input placeholder={unit.targetOS === 'windows' ? 'D:\\apps\\orders' : '/opt/apps/orders'}/></Form.Item>
                    {template.requiresEntry && <Form.Item name="entry" label="制品内入口相对路径" rules={[{required: true, whitespace: true}]}><Input placeholder={template.hosting === 'environment' ? (unit.targetOS === 'windows' ? 'runtime/bin/node.exe' : 'bin/node') : (template.hosting === 'wrapper' || template.hosting === 'native') && !template.requiresInterpreter ? 'app.exe' : template.runtime === 'nodejs' ? 'dist/server.js' : template.runtime === 'python' ? 'app.py' : 'app'}/></Form.Item>}
                    {template.requiresInterpreter && <Form.Item name="interpreter" label={template.hosting === 'wrapper' ? '制品内解释器的逻辑绝对路径' : '目标资产解释器绝对路径'} extra={template.hosting === 'wrapper' ? '填写发布根目录内的路径，例如 D:\\apps\\orders\\runtime\\node.exe；打包时需包含 runtime/node.exe。' : undefined} rules={[{required: true, whitespace: true}]}><Input/></Form.Item>}
                    {unit.mode === 'windows-service' && <>
                        <Form.Item name="serviceName" label="Agent 登记的服务短名" initialValue={unit.slug} rules={[{required:true}]}><Input/></Form.Item>
                        <Form.Item name="account" label="Agent 登记的服务账号" initialValue="LocalService"><Select options={['LocalService','NetworkService'].map(value=>({value,label:value}))}/></Form.Item>
                        {template.hosting === 'native' && <Form.Item name="scmWorkingDirectory" label="目标 Windows 系统目录" initialValue={'C:\\Windows\\System32'} rules={[{required:true}]}><Input/></Form.Item>}
                        {template.hosting !== 'environment' && <Form.Item name="arguments" label="应用启动参数" extra="每行一个参数。解释器所需的应用入口由模板填写。" getValueProps={(value?: string[])=>({value:value?.join('\n') ?? ''})} getValueFromEvent={e=>e.target.value ? e.target.value.split(/\r?\n/) : []}><Input.TextArea rows={3}/></Form.Item>}
                    </>}
                    {unit.mode === 'systemd' && <Form.Item name="user" label="独立非 root 系统账号" rules={[{required: true, whitespace: true}]}><Input/></Form.Item>}
                    {unit.mode === 'systemd' && <Form.Item name="group" label="运行组" extra="填写目标 Agent 为此单元登记的非 root 组。留空时使用与账号相同的组名。"><Input/></Form.Item>}
                    {template.hosting === 'environment' && unit.targetOS === 'windows' && <>
                        <Form.Item name="runtimeConsumerUnit" label="使用运行时的 Windows 服务单元 ID" rules={[{required:true}]}><Input/></Form.Item>
                        <Form.Item name="runtimeConsumerName" label="消费服务短名" rules={[{required:true}]}><Input/></Form.Item>
                    </>}
                    {unit.mode === 'iis-proxy' && <Form.Item name="upstreamPort" label="后端服务的本机 HTTP 端口" rules={[{required: true}]}><InputNumber min={1024} max={65535} precision={0}/></Form.Item>}
                    {unit.mode !== 'files' && template.hosting !== 'environment'  && <Form.Item name="port" label={unit.mode.startsWith('iis-') ? 'HTTP 站点端口' : unit.mode === 'windows-service' ? 'HTTP 健康检查端口' : 'HTTP 健康检查端口（可选）'} rules={unit.mode.startsWith('iis-') || unit.mode === 'windows-service' ? [{required: true}] : []}><InputNumber min={1} max={65535} precision={0}/></Form.Item>}
                </Form> : <Space orientation="vertical" style={{width: '100%'}}>
                    <Alert type="warning" title="请核对路径、账号、端口及准备要求" description="尚未保存，也未在资产上执行任何动作。"/>
                    <Typography.Paragraph><pre style={{whiteSpace: 'pre-wrap', overflowWrap: 'anywhere'}}>{JSON.stringify(preview.config, null, 2)}</pre></Typography.Paragraph>
                    {versioning && reviewInput && <><Typography.Text copyable>{preview.sha256}</Typography.Text>
                        <Button loading={busy} disabled={disabled || !!pinnedRevision} onClick={async () => {
                            try {
                                setBusy(true); setError('');
                                const version = await projectReleaseApi.pinTemplateVersion(projectId, unit.id, reviewInput, preview.sha256);
                                setPinnedRevision(version.revision);
                            } catch (cause) {setError((cause as Error).message);}
                            finally {setBusy(false);}
                        }}>{pinnedRevision ? '已保存方案 v'+pinnedRevision : '确认以上内容并保存固定版本'}</Button></>}
                    <Button onClick={() => setPreview(undefined)}>返回修改</Button>
                </Space>}
            </>}
        </Modal>
    </>;
}
