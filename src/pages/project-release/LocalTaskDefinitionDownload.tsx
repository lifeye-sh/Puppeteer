import {useMutation, useQuery} from '@tanstack/react-query';
import {Alert, Button, Space, Typography} from 'antd';
import {projectReleaseApi, type ReleasePlanDetail} from '@/api/project-release-api';
import {useBackendRuntime} from '@/hook/BackendRuntimeContext';

function canExportLocalTask(plan: ReleasePlanDetail) {
    const {unit, runtime, environment, variables} = plan.snapshot;
    return plan.canEdit && plan.configurationChanged === false && plan.snapshotRedacted === false &&
        unit.mode === 'task' && ['linux', 'windows'].includes(unit.targetOS) && !!runtime?.process && !!runtime.taskResult &&
        (!runtime.taskSchedule || runtime.taskSchedule.owner === 'system') &&
        ['test', 'staging'].includes(environment.tier) && !environment.policy?.requireApproval && variables?.length === 0;
}

export default function LocalTaskDefinitionDownload({projectId, plan}: {projectId: string; plan: ReleasePlanDetail}) {
    const {account} = useBackendRuntime();
    const eligible = canExportLocalTask(plan);
    const reviews = useQuery({
        queryKey: ['project-release-reviews', account.id, projectId, plan.id],
        queryFn: () => projectReleaseApi.planReviews(projectId, plan.id),
        enabled: eligible, retry: false, refetchInterval: 15000,
    });
    const download = useMutation({mutationFn: async () => {
        const fresh = await projectReleaseApi.localTaskDefinition(projectId, plan.id);
        if (fresh.format !== 'nt-local-task-v1' || fresh.planId !== plan.id || fresh.snapshotSha256 !== plan.snapshotSha256) {
            throw new Error('下载的定义与当前计划快照不匹配，请刷新发布计划。');
        }
        return fresh;
    }});
    if (!eligible || reviews.isError || !reviews.data?.canRequest || reviews.data.requireApproval !== false) return null;

    return <Space orientation="vertical" style={{marginBlock: 12}}>
        <Button loading={download.isPending} onClick={() => download.mutate(undefined, {onSuccess: fresh => {
            const file = new Blob([JSON.stringify(fresh, null, 2) + '\n'], {type: 'application/json;charset=utf-8'});
            const url = URL.createObjectURL(file);
            const link = document.createElement('a');
            link.href = url;
            link.download = `nt-task-${fresh.planId}.json`;
            link.click();
            setTimeout(() => URL.revokeObjectURL(url), 1000);
        }})}>下载本地任务定义</Button>
        <Typography.Text type="secondary">在目标机核对程序和参数，再用本机账号运行任务并生成结果 ZIP。</Typography.Text>
        {download.isError && <Alert type="error" showIcon title={download.error.message}/>}
    </Space>;
}
