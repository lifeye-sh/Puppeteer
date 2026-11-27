import {Alert, Button, Spin} from 'antd';
import {useQuery} from '@tanstack/react-query';
import {Link} from 'react-router-dom';
import requests from '@/api/core/requests';
import type {ProjectEnvironment} from '@/api/project-release-api';
import {useBackendRuntime} from '@/hook/BackendRuntimeContext';

type PlanLink = {unitId: string; planId: string; planName: string};
type VerifiedPlan = PlanLink & {environmentId: string; unitName: string; checkedAt: string; version: string};
type PendingReview = PlanLink & {reviewId: string; environment: string; expiresAt: string};
type Overview = {verified: VerifiedPlan[]; pending: PendingReview[]; pendingCount: number};

function planLink(item: PlanLink) {
    return '?' + new URLSearchParams({view: 'releases', unitId: item.unitId, planId: item.planId});
}

export default function ProjectReleaseOverview({projectId, environments}: {projectId: string; environments: ProjectEnvironment[]}) {
    const {account} = useBackendRuntime();
    const summary = useQuery({queryKey: ['project-release-overview', account.id, projectId], retry: false, refetchInterval: 30000,
        queryFn: () => requests.get<Overview>('/projects/' + projectId + '/release-overview', {errorMode: 'local'})});
    if (summary.isPending) return <Spin aria-label="正在读取环境发布摘要"/>;
    if (summary.error) return <Alert type="error" showIcon title="读取环境发布摘要失败" description={summary.error.message}
        action={<Button onClick={() => void summary.refetch()}>重试</Button>}/>;
    const {verified, pending, pendingCount} = summary.data;
    const byEnvironment = new Map(verified.map(item => [item.environmentId, item]));
    return <div className="pr-work-overview-panels">
        <section className="pr-work-card"><h2>各环境最近核验的发布</h2>
            {environments.length === 0 && <p className="pr-work-muted">创建环境后可查看该环境最近核验的部署单元。</p>}
            {environments.map(env => {
                const item = byEnvironment.get(env.id);
                return <div key={env.id} className="pr-work-summary-row"><strong>{env.name}</strong>
                    {item ? <div><Link to={planLink(item)}>{item.version} · {item.unitName}</Link>
                        <small>计划全部目标已核验 · {new Date(item.checkedAt).toLocaleString()}</small></div> :
                        <span className="pr-work-muted">暂无全部目标均已核验的计划</span>}</div>;
            })}
        </section>
        <section className="pr-work-card"><h2>待我审批{pendingCount > 0 && '（' + pendingCount + '）'}</h2>
            {!pendingCount && <p className="pr-work-muted">当前没有等待你审批的发布申请。</p>}
            {pending.map(item => <div className="pr-work-summary-row" key={item.reviewId}>
                <Link to={planLink(item)}>{item.planName}</Link>
                <div>{item.environment}<small>{new Date(item.expiresAt).toLocaleString()} 到期</small></div>
            </div>)}
            {pendingCount > pending.length && <p className="pr-work-muted">显示最先到期的 {pending.length} 项。<Link to="?view=releases">查看发布计划</Link></p>}
        </section>
    </div>;
}
