import {useState} from 'react';
import {useQuery} from '@tanstack/react-query';
import {Alert, Button, Select, Space, Typography} from 'antd';
import {projectReleaseApi} from '@/api/project-release-api';
import {useBackendRuntime} from '@/hook/BackendRuntimeContext';
import Modal from '@/pages/backend/BackendFormModal';

export default function TemplateVersionPanel({project, unit, version, disabled, onApply}: {project: string; unit: string; version: number; disabled: boolean; onApply: () => Promise<unknown>}) {
    const {account, capabilities} = useBackendRuntime();
    const [open, setOpen] = useState(false);
    const [selected, setSelected] = useState<number>();
    const [reviewVersion, setReviewVersion] = useState(0);
    const [busy, setBusy] = useState(false);
    const [error, setError] = useState('');
    const query = useQuery({queryKey: ['reviewed-templates', account.id, project, unit], queryFn: () => projectReleaseApi.templateVersions(project, unit), enabled: open, retry: false, staleTime: 0});
    const pinned = query.data?.find(row => row.revision === selected);
    if (capabilities.features['projects.reviewed-templates']?.state !== 'available') return null;
    return <>
        <Button disabled={disabled} onClick={() => {setSelected(undefined); setError(''); setReviewVersion(version); setOpen(true);}}>已审查的方案版本</Button>
        <Modal title="已审查的方案版本" open={open} onCancel={() => !busy && setOpen(false)} confirmLoading={busy} okText="应用到运行配置"
            okButtonProps={{disabled: disabled || !pinned || !!query.error || reviewVersion !== version}} onOk={async () => {
                if (!pinned || disabled || busy || reviewVersion !== version) return;
                try {
                    setBusy(true); setError('');
                    await projectReleaseApi.saveRuntime(project, unit, {...pinned.preview.config, reviewedTemplate: {revision: pinned.revision, sha256: pinned.sha256}}, reviewVersion);
                    await onApply(); setOpen(false);
                } catch (cause) {setError((cause as Error).message);}
                finally {setBusy(false);}
            }}>
            <Space orientation="vertical" style={{width:'100%'}}>
                <Typography.Text>选择并核对版本后保存到当前单元。后续发布计划将保存该版本和摘要。</Typography.Text>
                {reviewVersion !== version && <Alert type="warning" title="单元已变化，请重新打开并核对版本"/>}
                {(error || query.error) && <Alert type="error" title={error || query.error?.message}/>}
                {query.data?.length === 0 && <Alert type="info" title="在语言模板预览中审查并保存第一个版本"/>}
                <Select placeholder="选择已审查版本" style={{width:'100%'}} loading={query.isFetching} disabled={busy} value={selected} onChange={setSelected}
                    options={query.data?.map(row => ({value:row.revision, label:`v${row.revision} · ${row.preview.template.name} · ${new Date(row.createdAt).toLocaleString()}`}))}/>
                {pinned && <><Typography.Text copyable>{pinned.sha256}</Typography.Text><pre style={{whiteSpace:'pre-wrap', overflowWrap:'anywhere'}}>{JSON.stringify(pinned.preview.config,null,2)}</pre>
                    <ul>{pinned.preview.template.requirements.map(r => <li key={r}>{r}</li>)}</ul></>}
            </Space>
        </Modal>
    </>;
}
