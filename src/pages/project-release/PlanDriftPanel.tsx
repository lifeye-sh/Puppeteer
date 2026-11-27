import {useState} from 'react';
import {useQuery} from '@tanstack/react-query';
import {Alert, Button, Space, Table, Typography} from 'antd';
import requests from '@/api/core/requests';
import {projectReleaseApi} from '@/api/project-release-api';
import {useBackendRuntime} from '@/hook/BackendRuntimeContext';

type Target = {assetId:string;name:string;status:string;actualSha256?:string;confirmedAt?:string;revision?:number;runId?:string;sourcePlanId?:string};
type Drift = {mode:string;expectedSha256:string;configurationChanged:boolean;targets:Target[]};
const comparisons:Record<string,string> = {unverified:'尚无当前修订的有效回执',matching:'制品一致',not_deployed:'该计划尚未部署',drifted:'实际制品偏离期望',superseded:'已由后续发布取代'};
const runtimeNames: Record<string,string> = {healthy:'健康',unhealthy:'不健康',removed:'已移除',previous_healthy:'已恢复上个健康版本',stopped:'已停止',not_running:'未运行',running:'运行中',absent:'服务不存在',definition_changed:'服务定义已变更',unverified:'未核实',not_configured:'未配置探针',active:'运行中',inactive:'未运行',failed:'失败'};
const label=(value:string)=>runtimeNames[value]??value;
function RuntimeCheck({projectId,mode,runId}:{projectId:string;mode:string;runId:string}){
    const {account}=useBackendRuntime();
    const [requested,setRequested]=useState(false);
    const check=useQuery({queryKey:['release-drift-runtime',account.id,projectId,mode,runId],enabled:requested,retry:false,refetchOnWindowFocus:false,queryFn:async()=>{
        if(mode==='windows-service'){
            const r=await projectReleaseApi.windowsRuntime(projectId,runId);
            return {at:r.checkedAt,text:label(r.state)+' · '+label(r.health)};
        }
        if(mode==='systemd'){
            const r=await projectReleaseApi.serviceRuntime(projectId,runId);
            return {at:r.observedAt,text:label(r.activeState)+' · '+label(r.health)+(r.startupMatches?'':' · 启动配置已偏离')};
        }
        const r=await projectReleaseApi.fileRuntime(projectId,runId,mode==='docker-compose'?'compose':'iis');
        return {at:r.observedAt,text:label(r.state)};
    }});
    return <Space orientation="vertical" size={0}>
        <Button size="small" loading={check.isFetching} onClick={()=>requested?void check.refetch():setRequested(true)}>核验现场状态</Button>
        {requested&&check.error&&<Typography.Text type="danger">{check.error.message}</Typography.Text>}
        {requested&&!check.error&&check.data&&<Typography.Text>{check.data.text} · {new Date(check.data.at).toLocaleString()}</Typography.Text>}
    </Space>;
}
export default function PlanDriftPanel({projectId,planId}:{projectId:string;planId:string}){
    const {account}=useBackendRuntime();
    const report=useQuery({queryKey:['release-plan-drift',account.id,projectId,planId],queryFn:()=>requests.get<Drift>('/projects/'+projectId+'/plans/'+planId+'/drift',{errorMode:'local'}),retry:false});
    const d=report.error?undefined:report.data;
    return <Space orientation="vertical" style={{width:'100%'}}>
        <Space><Typography.Text strong>期望与实际版本</Typography.Text><Button size="small" loading={report.isFetching} onClick={()=>void report.refetch()}>核对最新回执</Button></Space>
        {report.error&&<Alert type="error" title={report.error.message}/>}
        {d&&<>
            <Typography.Text copyable={{text:d.expectedSha256}}>计划制品 SHA-256 · {d.expectedSha256}</Typography.Text>
            {d.configurationChanged&&<Alert type="warning" title="当前配置与冻结计划已发生变化"/>}
            <Table<Target> size="small" rowKey="assetId" pagination={false} dataSource={d.targets} scroll={{x:700}} columns={[
                {title:'目标',dataIndex:'name'},
                {title:'与计划对照',render:(_,t)=>comparisons[t.status]??t.status},
                {title:'最近确认版本',render:(_,t)=>t.confirmedAt?<Space orientation="vertical" size={0}>
                    {t.actualSha256?<Typography.Text copyable={{text:t.actualSha256}} title={t.actualSha256}>{t.actualSha256.slice(0,12)}</Typography.Text>:'已确认移除'}
                    <Typography.Text type="secondary">修订 {t.revision} · {new Date(t.confirmedAt).toLocaleString()}</Typography.Text>
                    {t.runId&&<Typography.Text type="secondary" copyable={{text:t.runId}}>运行 {t.runId.slice(0,8)}</Typography.Text>}
                </Space>:'—'},
                {title:'现场状态',render:(_,t)=>t.runId&&['windows-service','systemd','docker-compose','iis-static','iis-aspnet','iis-proxy'].includes(d.mode)?<RuntimeCheck key={t.runId} projectId={projectId} mode={d.mode} runId={t.runId}/>: '—'},
            ]}/>
        </>}
    </Space>;
}
