import {useRef, useState} from 'react';
import {useQuery, useQueryClient} from '@tanstack/react-query';
import {Alert, Button, Modal, Popconfirm, Space, Table} from 'antd';
import {projectReleaseApi, type WindowsServiceAction} from '@/api/project-release-api';
import {useBackendRuntime} from '@/hook/BackendRuntimeContext';

const actions = {start:'启动',stop:'停止',restart:'重启'};
const states = {running:'执行中',unknown:'结果待核实',succeeded:'已完成',failed:'未完成'};

export default function WindowsOperationsButton({projectId,runId,canStart,mode='windows'}: {projectId:string;runId:string;canStart:boolean;mode?:'windows'|'iis'|'compose'}) {
    const {account}=useBackendRuntime();
    const client=useQueryClient();
    const [open,setOpen]=useState(false);
    const [busy,setBusy]=useState(false);
    const [error,setError]=useState('');
    const pending=useRef<{action:WindowsServiceAction;idempotencyKey:string} | null>(null);
    const api = mode === 'windows' ? {list:projectReleaseApi.windowsOperations, start:projectReleaseApi.startWindowsOperation, resolve:projectReleaseApi.resolveWindowsOperation} : {list:projectReleaseApi.fileOperations, start:projectReleaseApi.startFileOperation, resolve:projectReleaseApi.resolveFileOperation};
    const name = {windows:'Windows 服务',iis:'IIS 站点',compose:'Compose 应用'}[mode];
    const key=['instance-operations',mode,account.id,projectId,runId];
    const history=useQuery({queryKey:key,queryFn:()=>api.list(projectId,runId),enabled:open,retry:false,refetchInterval:open?5000:false});
    const allowed=canStart && !!history.data && !history.error && (mode==='windows' || ('canOperate' in history.data && history.data.canOperate===true));
    const mutate=async (fn:()=>Promise<unknown>)=>{
        setBusy(true);setError('');
        try {await fn();}
        catch(e){setError((e as Error).message);}
        finally{
            await Promise.all([client.invalidateQueries({queryKey:key}),client.invalidateQueries({queryKey:[mode==='windows'?'project-windows-runs':'project-release-file-runs',account.id,projectId]})]);
            setBusy(false);
        }
    };
    function begin(action:WindowsServiceAction){
        if(!pending.current||pending.current.action!==action){pending.current={action,idempotencyKey:crypto.randomUUID()};}
        const input=pending.current;
        return mutate(async()=>{await api.start(projectId,runId,input);pending.current=null;});
    }
    return <>
        <Button onClick={()=>setOpen(true)}>管理{name}</Button>
        <Modal title={name+'管理'} open={open} onCancel={()=>setOpen(false)} footer={null} width={690}>
            <Space orientation="vertical" style={{width:'100%'}}>
                {(error||history.error)&&<Alert type="error" title={error||history.error?.message}/>}
                <Space>{(Object.keys(actions) as WindowsServiceAction[]).map(action=><Popconfirm key={action} title={actions[action]+'此资产上的'+name+'？'} onConfirm={()=>begin(action)} disabled={busy||!allowed}>
                    <Button disabled={busy||!allowed}>{actions[action]}</Button>
                </Popconfirm>)}</Space>
                <Table size="small" rowKey="id" loading={history.isLoading} dataSource={history.data?.items} pagination={{pageSize:8,showSizeChanger:false}} columns={[
                    {title:'操作',render:(_,r)=>actions[r.action]},
                    {title:'提交时间',render:(_,r)=>new Date(r.issuedAt).toLocaleString()},
                    {title:'状态',render:(_,r)=>states[r.state]},
                    {title:'结果核实',render:(_,r)=>(mode==='windows' ? r.reason!=='restored_requires_review' && (r.state==='running'||r.state==='unknown') && Date.parse(r.deadline)<=Date.now() : r.canReconcile===true) ?
                        <Button disabled={busy || !!history.error} onClick={()=>mutate(()=>api.resolve(projectId,r.id))}>核实当前状态</Button> : '—'}
                ]}/>
            </Space>
        </Modal>
    </>;
}

