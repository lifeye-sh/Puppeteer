import {useState} from 'react';
import {useMutation, useQuery} from '@tanstack/react-query';
import {Alert, Button, InputNumber, Popconfirm, Space, Typography} from 'antd';
import requests from '@/api/core/requests';
import {projectReleaseApi, type ReleasePlanDetail} from '@/api/project-release-api';
import {useBackendRuntime} from '@/hook/BackendRuntimeContext';

type TrafficRoute = {
    id: string; state: string; reason: string; version: number; weight: number;
    fresh: boolean; installed: boolean; gateOpen: boolean; blueAssetId: string; greenAssetId: string;
    report: {weight: number; version: number; blueHealthy: boolean; greenHealthy: boolean; greenRequests: number; greenErrors: number; maxLatencyMs: number};
    policy: {minRequests: number; maxErrorPercent: number; maxLatencyMs: number; observeSeconds: number};
    history?: {action:string;reason:string;weight:number;createdAt:string}[];
};
const states: Record<string, string> = {offline:'等待路由器连接',ready:'准备切流',observing:'观察新版本',live:'切换完成',rolled_back:'已要求流量返回蓝端'};
const actions: Record<string,string>={shift:'调整流量',finish:'完成切换',rollback:'恢复蓝端',automatic_rollback:'自动恢复蓝端',restore:'备份恢复后回到蓝端'};
const reasons: Record<string, string> = {lease_expired:'路由器连接超时',deployment_changed:'部署回执发生变化',green_probe:'绿端探测失败',error_rate:'绿端错误率超限',latency:'绿端响应过慢',operator:'操作员恢复蓝端',authorization:'发布授权发生变化',restored_requires_review:'恢复备份后需要重新复核'};

export default function TrafficReleasePanel({projectId,plan}:{projectId:string;plan:ReleasePlanDetail}) {
    const {account}=useBackendRuntime();
    const path='/projects/'+projectId+'/plans/'+plan.id+'/traffic';
    const routes=useQuery({queryKey:['release-traffic',account.id,projectId,plan.id],
        queryFn:()=>requests.get<{items:TrafficRoute[];canChange:boolean}>(path,{errorMode:'local'}),enabled:!plan.snapshotRedacted,
        refetchInterval:query=>query.state.data?.items.length?5000:false,retry:false});
    const reviews=useQuery({queryKey:['project-release-reviews',account.id,projectId,plan.id],queryFn:()=>projectReleaseApi.planReviews(projectId,plan.id),
        enabled:!!routes.data?.items.length&&routes.data.canChange,retry:false});
    const approved=reviews.data?.items.find(r=>r.state==='approved'&&!r.expired&&!r.contextChanged&&r.requesterId===account.id&&r.snapshotSha256===plan.snapshotSha256);
    const [weights,setWeights]=useState<Record<string,number>>({});
    const change=useMutation({mutationFn:({route,action,weight}:{route:TrafficRoute;action:string;weight?:number})=>
        requests.post(path,{routeId:route.id,version:route.version,action,weight,reviewId:approved?.id},{errorMode:'local'}),
        onSettled:()=>routes.refetch()});
    if(plan.snapshotRedacted)return null;
    if(routes.error)return <Alert type="error" title={routes.error.message}/>;
    if(!routes.data?.items.length)return null;
    const label=(id:string)=>plan.targets.find(t=>t.asset?.id===id)?.asset?.name??id;
    return <Space orientation="vertical" style={{width:'100%'}}>
        <Typography.Title level={5}>蓝绿与灰度流量</Typography.Title>
        {routes.data.items.map(route=>{
            const {policy,report}=route;
            const weight=weights[route.id]??(route.weight<5?5:route.weight<25?25:route.weight<50?50:100);
            const canAdvance=route.gateOpen&&!!reviews.data&&(!reviews.data.requireApproval||!!approved)&&!plan.configurationChanged;
            return <Space orientation="vertical" key={route.id} style={{width:'100%'}}>
                <Typography.Text strong>{states[route.state]??route.state} · 蓝端 {label(route.blueAssetId)} / 绿端 {label(route.greenAssetId)}</Typography.Text>
                <span>目标绿端流量 {route.weight}% · {route.fresh?'路由器报告 '+report.weight+'%':'等待最新流量报告'}</span>
                <span>蓝端探测 {route.fresh?(report.blueHealthy?'正常':'失败'):'待确认'} · 绿端探测 {route.fresh?(report.greenHealthy?'正常':'失败'):'待确认'} · 两端部署回执{route.installed?'已核对':'待核对'}</span>
                {route.fresh&&<span>最近一分钟绿端处理 {report.greenRequests} 个请求，出现 {report.greenErrors} 次错误，响应头最长耗时 {report.maxLatencyMs} 毫秒。</span>}
                <Typography.Text type="secondary">每次调整后观察 {policy.observeSeconds} 秒。有绿端流量时，至少需要 {policy.minRequests} 个请求，错误率上限 {policy.maxErrorPercent}%，响应头耗时上限 {policy.maxLatencyMs} 毫秒。</Typography.Text>
                {route.reason&&<Alert type="warning" title={reasons[route.reason]??route.reason}/>}
                {!!route.history?.length&&<details><summary>流量变更记录</summary><ul>{route.history.map(event=><li key={event.createdAt}>
                    {new Date(event.createdAt).toLocaleString()} · {actions[event.action]??event.action} · 绿端 {event.weight}% {reasons[event.reason]}
                </li>)}</ul></details>}
                {routes.data?.canChange&&<Space wrap>
                    {route.weight<100&&<><InputNumber aria-label="绿端流量百分比" min={route.weight+1} max={100} precision={0} value={weight} onChange={v=>setWeights(old=>({...old,[route.id]:v??0}))}/>
                    <Popconfirm title={'将 '+weight+'% 的请求转到绿端？'} onConfirm={()=>change.mutate({route,action:'shift',weight})}>
                        <Button disabled={!canAdvance||weight<=route.weight||weight>100||change.isPending}>调整流量</Button></Popconfirm></>}
                    {route.state==='observing'&&route.weight===100&&<Button disabled={!canAdvance||change.isPending} onClick={()=>change.mutate({route,action:'finish'})}>完成切换</Button>}
                    {route.weight>0&&<Popconfirm title="将全部流量恢复至蓝端？" onConfirm={()=>change.mutate({route,action:'rollback'})}><Button disabled={change.isPending}>恢复蓝端</Button></Popconfirm>}
                    {reviews.data?.requireApproval&&!approved&&<Typography.Text type="secondary">增加流量需要当前申请人的有效审批。</Typography.Text>}
                </Space>}
            </Space>;
        })}
        {change.error&&<Alert type="error" title={change.error.message}/>}
    </Space>;
}
