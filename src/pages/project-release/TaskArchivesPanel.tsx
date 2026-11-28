import {useState} from 'react';
import {useMutation, useQuery} from '@tanstack/react-query';
import {Alert, Button, Drawer, Popconfirm, Space, Table, Typography, Upload} from 'antd';
import TaskBindingsPanel from './TaskBindingsPanel';
import requests, {baseUrl} from '@/api/core/requests';
import {projectReleaseApi, type ReleasePlanDetail} from '@/api/project-release-api';
import {useBackendRuntime} from '@/hook/BackendRuntimeContext';

interface Archive {
    sha256: string;
    size: number;
    uploadedBy: string;
    bindingId?: string;
    archivedAt: string;
    receipt: {
        runId: string; status: string; startedAt: string; finishedAt: string; reason?: string; exitCode?: number;
        stdout: {bytes: number; capturedBytes: number}; stderr: {bytes: number; capturedBytes: number};
        files: {path: string; size: number; sha256: string}[]; missing?: string[]; stale?: string[];
    };
}
const states: Record<string,string> = {succeeded:'成功',failed:'失败',timed_out:'超时',canceled:'已取消',unknown:'结果未知'};
const reasons: Record<string,string> = {start_failed:'程序未启动',signal:'进程被信号终止',exit_code:'退出码未满足条件',no_exit_status:'缺少退出状态',cleanup_failed:'进程清理未确认',required_files:'结果文件未满足条件'};

export default function TaskArchivesPanel({projectId, plan}: {projectId: string; plan: ReleasePlanDetail}) {
    const {account}=useBackendRuntime();
    const [logRun,setLogRun]=useState<string>();
    const [validation,setValidation]=useState('');
    const path='/projects/'+projectId+'/plans/'+plan.id+'/task-archives';
    const eligible=plan.snapshot.unit.mode==='task' && !!plan.snapshot.runtime?.taskResult && !plan.snapshotRedacted;
    const access=useQuery({queryKey:['task-archive-access',account.id,projectId,plan.snapshot.environment.id],queryFn:()=>projectReleaseApi.environmentAccess(projectId,plan.snapshot.environment.id),enabled:eligible,retry:false});
    const list=useQuery({queryKey:['task-archives',account.id,projectId,plan.id],queryFn:()=>requests.get<Archive[]>(path,{errorMode:'local'}),enabled:eligible && !!access.data?.operate,retry:false});
    const streams=useQuery({queryKey:['task-archive-streams',account.id,projectId,plan.id,logRun],queryFn:()=>requests.get<{stdout:string;stderr:string}>(path+'/'+logRun+'/streams',{errorMode:'local'}),enabled:!!logRun&&!!access.data?.operate,retry:false,gcTime:0});
    const action=useMutation({mutationFn:async (input:File|string)=>{
        if(typeof input==='string') {
            await requests.delete(path+'/'+input,{errorMode:'local'});
        } else {
            const res=await fetch(baseUrl()+path,{method:'POST',headers:{'Content-Type':'application/zip'},body:input});
            if(!res.ok) {
                const problem=await res.json().catch(()=>null) as {message?:string}|null;
                throw new Error(problem?.message || '结果包上传失败（HTTP '+res.status+'）');
            }
        }
    },onSuccess:()=>list.refetch()});
    if(!eligible || !access.data?.operate)return null;
    return <Space orientation="vertical" style={{width:'100%',marginBlock:16}}>
        <TaskBindingsPanel projectId={projectId} plan={plan} deploy={access.data.deploy}/>
        <Typography.Title level={5}>任务结果归档</Typography.Title>
        <Typography.Text type="secondary">上传本机运行器生成的 ZIP。归档记录提交人和文件摘要，保留两路控制台输出。</Typography.Text>
        <Upload accept=".zip,application/zip" showUploadList={false} disabled={action.isPending} beforeUpload={file=>{
            setValidation('');action.reset();
            if(file.size>17*1024*1024) setValidation('结果包不能超过 17 MiB');
            else action.mutate(file);
            return false;
        }}><Button loading={action.isPending}>上传任务结果</Button></Upload>
        {(validation || action.error || list.error) && <Alert type="error" showIcon title={validation || action.error?.message || list.error?.message}/>}
        <Table<Archive> rowKey={r=>r.receipt.runId} size="small" loading={list.isFetching} dataSource={list.data ?? []} pagination={{pageSize:5}} expandable={{expandedRowRender:r=><Space orientation="vertical">
            <span>运行 ID {r.receipt.runId}</span>
            <span>开始 {new Date(r.receipt.startedAt).toLocaleString()} · 结束 {new Date(r.receipt.finishedAt).toLocaleString()}</span>
            <span>标准输出 {r.receipt.stdout.capturedBytes} / {r.receipt.stdout.bytes} 字节 · 标准错误 {r.receipt.stderr.capturedBytes} / {r.receipt.stderr.bytes} 字节</span>
            <span>{r.bindingId ? "登记目标机回传" : "操作员上传"} · 授权账号 {r.uploadedBy} · ZIP {r.size} 字节</span>
            <Typography.Text copyable>{r.sha256}</Typography.Text>
            {r.receipt.files.map(f=><span key={f.path}>{f.path}（{f.size} 字节） <Typography.Text copyable>{f.sha256}</Typography.Text></span>)}
            {r.receipt.missing?.length ? <span>缺少文件 {r.receipt.missing.join('、')}</span>:null}
            {r.receipt.stale?.length ? <span>未更新文件 {r.receipt.stale.join('、')}</span>:null}
        </Space>}} columns={[
            {title:'归档时间',render:(_,r)=>new Date(r.archivedAt).toLocaleString()},
            {title:'运行结果',render:(_,r)=><>{states[r.receipt.status]??r.receipt.status} {r.receipt.reason && (reasons[r.receipt.reason]??r.receipt.reason)}</>},
            {title:'退出码',render:(_,r)=>r.receipt.exitCode ?? '—'},
            {title:'操作',render:(_,r)=><Space><Button onClick={()=>setLogRun(r.receipt.runId)}>查看输出</Button><Button href={baseUrl()+path+'/'+r.receipt.runId}>下载结果包</Button><Popconfirm title="删除这份任务结果归档？" onConfirm={()=>action.mutate(r.receipt.runId)}><Button danger disabled={action.isPending}>删除</Button></Popconfirm></Space>}
        ]}/>
        <Drawer title="任务控制台输出" open={!!logRun} onClose={()=>setLogRun(undefined)} size="large">
            {streams.isFetching&&<Typography.Text>正在读取输出…</Typography.Text>}
            {streams.error&&<Alert type="error" title={streams.error.message}/>}
            {streams.data&&(['stdout','stderr'] as const).map(k=><section key={k}><Typography.Title level={5}>{k==='stdout'?'标准输出':'标准错误'}</Typography.Title><pre style={{whiteSpace:'pre-wrap',overflowWrap:'anywhere'}}>{streams.data[k]||'（空）'}</pre></section>)}
        </Drawer>
    </Space>;
}
