import {useState} from 'react';
import {useQueryClient} from '@tanstack/react-query';
import {Alert, Button, Descriptions, Typography} from 'antd';
import Modal from '@/pages/backend/BackendFormModal';
import {useBackendRuntime} from '@/hook/BackendRuntimeContext';
import {projectReleaseApi, type FileRollbackPreview} from '@/api/project-release-api';

export default function WindowsRollbackButton({project,run,onPlanPrepared}:{project:string;run:string;onPlanPrepared:(id:string)=>void}) {
    const {account}=useBackendRuntime();
    const client=useQueryClient();
    const [preview,setPreview]=useState<FileRollbackPreview & {idempotencyKey:string}>();
    const [open,setOpen]=useState(false);
    const [busy,setBusy]=useState(false);
    const [error,setError]=useState('');
    const inspect=async()=>{
        setOpen(true);setBusy(true);setError('');setPreview(undefined);
        try {setPreview({...await projectReleaseApi.windowsRollbackPreview(project,run),idempotencyKey:crypto.randomUUID()});}
        catch(cause){setError((cause as Error).message);}
        finally {setBusy(false);}
    };
    const prepare=async()=>{
        if(!preview || busy)return;
        setBusy(true);setError('');
        try {
            const result=await projectReleaseApi.prepareWindowsRollback(project,run,{currentRevision:preview.currentRevision,unitVersion:preview.unitVersion,idempotencyKey:preview.idempotencyKey});
            await Promise.all(['project-release-plans','project-release-configuration','project-release-unit-artifact'].map(key=>client.invalidateQueries({queryKey:[key,account.id,project]})));
            setOpen(false);onPlanPrepared(result.id);
        } catch(cause){setError((cause as Error).message);}
        finally {setBusy(false);}
    };
    return <>
        <Button onClick={()=>void inspect()} disabled={busy}>准备制品回退</Button>
        <Modal title="生成 Windows 服务制品回退计划" open={open} okText="生成计划" onOk={()=>void prepare()} confirmLoading={busy} okButtonProps={{disabled:!preview}} onCancel={()=>{if(!busy)setOpen(false);}}>
            {error && <Alert type="error" title={error}/>}
            {preview && <>
                <Descriptions column={1} items={[
                    {key:'version',label:'历史制品版本',children:preview.artifactVersion},
                    {key:'digest',label:'SHA-256',children:<Typography.Text copyable>{preview.artifactSha256}</Typography.Text>},
                    {key:'revision',label:'服务实例修订',children:`历史 ${preview.sourceRevision} · 当前 ${preview.currentRevision}`},
                ]}/>
                <Typography.Paragraph>新计划使用此历史制品、当前服务配置和当前环境变量。核对后按该环境的审批策略发布到原资产。</Typography.Paragraph>
            </>}
        </Modal>
    </>;
}
