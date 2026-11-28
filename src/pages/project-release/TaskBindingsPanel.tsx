import {useState} from 'react';
import {useMutation, useQuery} from '@tanstack/react-query';
import {Alert, Button, Popconfirm, Select, Space, Table, Typography} from 'antd';
import requests from '@/api/core/requests';
import {projectReleaseApi, type ReleasePlanDetail} from '@/api/project-release-api';
import {useBackendRuntime} from '@/hook/BackendRuntimeContext';

interface Binding {id:string;assetId:string;owner:'system'|'platform'|'manual';nextAt:string|null;currentRun?:string;queued:boolean;registered:boolean;revoked:boolean;lastPoll:string|null}
interface Event {runId:string;bindingId:string;at:string;state:string;trigger:string}
const owners={system:'目标机系统调度',platform:'平台定时调度',manual:'平台按需派发'};
const states:Record<string,string>={running:'运行中',succeeded:'成功',failed:'失败',timed_out:'超时',canceled:'已取消',unknown:'未知',missed:'已跳过漏跑',overlap:'已跳过重叠触发'};

export default function TaskBindingsPanel({projectId,plan,deploy}:{projectId:string;plan:ReleasePlanDetail;deploy:boolean}){
    const {account}=useBackendRuntime();
    const path='/projects/'+projectId+'/plans/'+plan.id+'/task-bindings';
    const [asset,setAsset]=useState<string>();
    const [review,setReview]=useState<string>();
    const reviews=useQuery({queryKey:['task-binding-reviews',account.id,projectId,plan.id],queryFn:()=>projectReleaseApi.planReviews(projectId,plan.id),retry:false,refetchInterval:15000});
    const approvals=reviews.data?.items.filter(r=>r.requesterId===account.id&&r.state==='approved'&&!r.expired&&!r.contextChanged)??[];
    const options=plan.targets.flatMap(t=>t.asset?[{label:t.asset.name,value:t.asset.id}]:[]);
    const list=useQuery({queryKey:['local-task-bindings',account.id,projectId,plan.id],queryFn:()=>requests.get<{bindings:Binding[];events:Event[]}>(path,{errorMode:'local'}),retry:false,refetchInterval:12000});
    const mutation=useMutation({mutationFn:async(action:{type:'create'|'run'|'resolve'|'revoke';binding?:Binding;key?:string})=>{
        if(action.type==='create'){
            const packet=await requests.post<{id:string;token:string}>(path,{assetId:asset,snapshotSha256:plan.snapshotSha256,reviewId:review},{errorMode:'local'});
            const blob=new Blob([JSON.stringify(packet)],{type:'application/json'});
            const href=URL.createObjectURL(blob),link=document.createElement('a');link.href=href;link.download='nt-task-binding-'+packet.id+'.json';link.click();setTimeout(()=>URL.revokeObjectURL(href),1000);
        }else if(action.type==='revoke'){
            await requests.delete(path+'/'+action.binding!.id,{errorMode:'local'});
        }else{
            await requests.post(path+'/'+action.binding!.id+'/'+action.type,action.type==='run'?{requestId:action.key}:{runId:action.binding!.currentRun},{errorMode:'local'});
        }
    },onSettled:()=>list.refetch()});
    const canCreate=deploy&&!plan.configurationChanged&&!!reviews.data?.canRequest&&!reviews.error&&!plan.snapshot.variables?.length;
    const busy=mutation.isPending;
    return <Space orientation="vertical" style={{width:'100%'}}>
        <Typography.Title level={5}>任务登记与调度</Typography.Title>
        {canCreate&&<Space wrap><Select value={asset} onChange={setAsset} style={{minWidth:200}} options={options} placeholder="选择登记的目标资产"/>
            {reviews.data?.requireApproval&&<Select value={review} onChange={setReview} style={{minWidth:210}} options={approvals.map(r=>({value:r.id,label:r.reason}))} placeholder="选择本人的有效审批"/>}
            <Button disabled={!asset||busy||(reviews.data?.requireApproval&&!approvals.some(r=>r.id===review))} onClick={()=>mutation.mutate({type:'create'})}>下载专用登记凭据</Button></Space>}
        {canCreate&&<Typography.Text type="secondary">在目标机用 nt-task-run enroll 核对并登记固定程序，再用 install-schedule 安装本机定时任务。登记凭据仅提供一次。</Typography.Text>}
        {(list.error||mutation.error)&&<Alert type="error" title={mutation.error?.message||list.error?.message} showIcon/>}
        <Table<Binding> rowKey="id" size="small" pagination={false} dataSource={list.data?.bindings??[]} columns={[
            {title:'资产',render:(_,b)=>options.find(o=>o.value===b.assetId)?.label??b.assetId},
            {title:'调度归属',render:(_,b)=>owners[b.owner]},
            {title:'状态',render:(_,b)=>b.revoked?'已撤销':b.currentRun?'等待结果':b.queued?'等待目标机领取':b.registered?'已登记':'等待本机登记'},
            {title:'最近联系',render:(_,b)=>b.lastPoll?new Date(b.lastPoll).toLocaleString():'—'},
            {title:'下次平台触发',render:(_,b)=>b.nextAt?new Date(b.nextAt).toLocaleString():'—'},
            {title:'操作',render:(_,b)=><Space wrap>{canCreate&&b.registered&&!b.revoked&&b.owner!=='system'&&<Button disabled={busy||b.queued||!!b.currentRun} onClick={()=>mutation.mutate({type:'run',binding:b,key:crypto.randomUUID()})}>运行一次</Button>}
                {!!b.currentRun&&<Popconfirm title="已在目标机核实任务和子进程均已结束？" description="本次运行将记为未知，并释放后续调度。" onConfirm={()=>mutation.mutate({type:'resolve',binding:b})}><Button disabled={busy}>核实并解除占用</Button></Popconfirm>}
                {(!b.revoked||!b.currentRun)&&<Popconfirm title="撤销本机登记凭据？" onConfirm={()=>mutation.mutate({type:'revoke',binding:b})}><Button danger disabled={busy}>撤销</Button></Popconfirm>}</Space>}
        ]}/>
        {!!list.data?.events.length&&<Table<Event> rowKey="runId" size="small" pagination={{pageSize:5}} dataSource={list.data.events} columns={[
            {title:'触发时间',render:(_,e)=>new Date(e.at).toLocaleString()},{title:'运行 ID',dataIndex:'runId'},{title:'结果',render:(_,e)=>states[e.state]??e.state}
        ]}/>}
    </Space>;
}
