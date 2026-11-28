import {useRef, useState} from 'react';
import {useQueryClient} from '@tanstack/react-query';
import {Alert, Button, Form, Input, Select, Space, Typography} from 'antd';
import Modal from '@/pages/backend/BackendFormModal';
import {useBackendRuntime} from '@/hook/BackendRuntimeContext';
import {projectReleaseApi, type GeneratedProjectSecret, type GeneratedSecretPurpose, type ProjectSecret, type ProjectSecrets} from '@/api/project-release-api';
import ProjectSecretReferences from './ProjectSecretReferences';

export const secretNameRule = {pattern: /^[A-Z_][A-Z0-9_]{0,127}$/, message: '使用大写字母、数字和下划线，不能以数字开头'};

type Props = {
    projectId: string;
    secret?: ProjectSecret;
    webhookName?: string;
    onClose: () => void;
    onComplete: (secret: ProjectSecret) => void;
};

export default function ProjectSecretGenerationDialog({projectId, secret, webhookName, onClose, onComplete}: Props) {
    const {account} = useBackendRuntime();
    const cache = useQueryClient();
    const [form] = Form.useForm<{name?: string; purpose: GeneratedSecretPurpose}>();
    const [busy, setBusy] = useState(false);
    const submitting = useRef(false);
    const attempt = useRef<{name: string; purpose: GeneratedSecretPurpose; key: string} | null>(null);
    // A signing value belongs only to this mounted result dialog. Query caches contain metadata.
    const [result, setResult] = useState<GeneratedProjectSecret>();
    const [error, setError] = useState('');
    const purpose = Form.useWatch('purpose', form);
    const fixedPurpose = webhookName !== undefined ? 'webhook' : secret?.purpose;
    const generate = async () => {
        if (submitting.current) return;
        submitting.current = true;
        try {
            const values = await form.validateFields();
            setBusy(true);
            setError('');
            const name = secret?.name ?? values.name!;
            const selected = values.purpose;
            if (!attempt.current || attempt.current.name !== name || attempt.current.purpose !== selected) {
                attempt.current = {name, purpose: selected, key: crypto.randomUUID()};
            }
            const response = secret
                ? await projectReleaseApi.generateSecretVersion(projectId, secret, selected, attempt.current.key)
                : await projectReleaseApi.generateSecret(projectId, name, selected, attempt.current.key);
            const key = ['project-release-secrets', account.id, projectId];
            cache.setQueryData<ProjectSecrets>(key, old => {
                if (!old) return old;
                const item = response.secret;
                const current = old.items.find(s => s.id === item.id);
                if (current && current.version > item.version) return old;
                return {...old, items: [...old.items.filter(s => s.id !== item.id), item].sort((a,b) => a.name.localeCompare(b.name))};
            });
            void cache.invalidateQueries({queryKey: key});
            void cache.invalidateQueries({queryKey: ['project-release-configuration', account.id, projectId]});
            void cache.invalidateQueries({queryKey: ['project-release-projects', account.id]});
            if (selected === 'webhook') setResult(response);
            else onComplete(response.secret);
        } catch (cause) {
            if (!(cause && typeof cause === 'object' && 'errorFields' in cause)) setError((cause as Error).message);
        } finally {
            submitting.current = false;
            setBusy(false);
        }
    };
    if (result) {
        const available = !result.replayed && !!result.value;
        return <Modal open title={available ? '保存签名密钥' : '此版本已生成'} onCancel={onClose}
            mask={{closable: false}} footer={<Button type="primary" onClick={() => available ? onComplete(result.secret) : onClose()}>
                {available && webhookName !== undefined ? '已保存，继续编辑规则' : '完成'}
            </Button>}>
            <Space orientation="vertical" size="middle" style={{width:'100%'}}>
                <Typography.Text strong>{result.secret.name} · v{result.secret.version}</Typography.Text>
                {available ? <>
                    <Typography.Text>请复制到 Webhook 发送端的密钥配置中。关闭此窗口后只能生成新版本。</Typography.Text>
                    <Typography.Text code copyable={{text:result.value}} style={{overflowWrap:'anywhere',userSelect:'all'}}>{result.value}</Typography.Text>
                </> : <Alert type="warning" showIcon title="此版本的签名值已随首次响应返回。若未保存，请在项目密钥中生成新版本。"/>}
            </Space>
        </Modal>;
    }
    return <Modal open title={secret ? '生成新版本 · '+secret.name : '生成项目密钥'}
        okText={secret ? '生成新版本' : webhookName !== undefined ? '生成并使用' : '生成密钥'} confirmLoading={busy}
        onOk={generate} onCancel={() => {if (!submitting.current) onClose();}}
        mask={{closable:!busy}} closable={!busy} cancelButtonProps={{disabled:busy}}>
        {error && <Alert type="error" showIcon title={error}/>}
        <Form form={form} layout="vertical" disabled={busy}
            initialValues={{name:webhookName, purpose:fixedPurpose ?? 'internal'}}>
            {!secret && <Form.Item name="name" label="密钥名称" rules={[{required:true,message:'请输入密钥名称'}, secretNameRule]}>
                <Input maxLength={128} autoComplete="off" placeholder={webhookName ?? 'APP_SECRET'}/>
            </Form.Item>}
            <Form.Item name="purpose" label="用途" rules={[{required:true}]}>
                <Select disabled={!!fixedPurpose || busy} options={[
                    {value:'internal',label:'应用内部使用'}, {value:'webhook',label:'Webhook 签名'}
                ]}/>
            </Form.Item>
            <Typography.Paragraph type="secondary">{purpose === 'webhook' ? '系统生成签名密钥，生成后可复制一次给发送端。' : '系统生成密钥，环境变量可直接按名称和版本引用。'}</Typography.Paragraph>
            {secret && <>
                <Typography.Paragraph>现有引用继续使用各自固定的版本，生成结果为 v{secret.version + 1}。</Typography.Paragraph>
                <ProjectSecretReferences projectId={projectId} secret={secret}/>
            </>}
        </Form>
    </Modal>;
}
