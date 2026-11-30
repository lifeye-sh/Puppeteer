import {Alert, Button, Space} from 'antd';
import {useQuery} from '@tanstack/react-query';
import {Link} from 'react-router-dom';
import {accessStatuses, lookupAccessSubmission} from './access-submission';
import {useBackendRuntime} from '@/hook/BackendRuntimeContext';

type Props = {submissionKey: string; id: string; status?: string};

export default function AccessRequestReceipt({submissionKey, id, status}: Props) {
    const {account, runtime} = useBackendRuntime();
    const current = useQuery({
        queryKey: ['access-request-status', runtime.instanceId, account.id, submissionKey],
        queryFn: async () => {
            const receipt = await lookupAccessSubmission(submissionKey);
            if (receipt.id !== id || !receipt.status) throw new Error('没有找到匹配的申请回执');
            return receipt.status;
        },
        enabled: false, retry: false,
    });
    const lastStatus = current.data ?? status;
    return <Alert type="info" showIcon title="访问申请已提交" description={<Space wrap>
        <span>申请编号 {id}</span>
        {lastStatus && <span aria-live="polite">{current.data ? '查询结果' : '最近回执'}：{accessStatuses[lastStatus] ?? lastStatus}</span>}
        <Button size="small" loading={current.isFetching} onClick={() => void current.refetch()}>刷新审批状态</Button>
        <Link to="/x-access-request">查看审批进度</Link>
        {current.isError && <span role="status">暂时无法取得新状态，可前往「我的申请」核对。</span>}
    </Space>}/>;
}
