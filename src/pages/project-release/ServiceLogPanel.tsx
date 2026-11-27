import {useState} from 'react';
import {useQuery} from '@tanstack/react-query';
import {Alert, Button, Space, Switch, Typography} from 'antd';
import {useBackendRuntime} from '@/hook/BackendRuntimeContext';
import {projectReleaseApi} from '@/api/project-release-api';

export default function ServiceLogPanel({projectId, runId}: {projectId: string; runId: string}) {
    const {account} = useBackendRuntime();
    const [opened, setOpened] = useState(false);
    const [follow, setFollow] = useState(false);
    const log = useQuery({queryKey: ['project-service-logs', account.id, projectId, runId], queryFn: () => projectReleaseApi.serviceLogs(projectId, runId), enabled: opened, retry: false, gcTime: 0, refetchInterval: follow ? 5000 : false});
    return <section style={{marginBlock: 16}}>
        <Typography.Title level={5}>当前服务日志</Typography.Title>
        <Typography.Paragraph type="secondary">查看当前启动实例的最近日志，最多 4 KiB。环境值已做脱敏；服务重启后显示新启动的日志，升级后请打开最新运行。</Typography.Paragraph>
        <Space wrap>
            <Button loading={log.isFetching} onClick={() => opened ? void log.refetch() : setOpened(true)}>{opened ? '刷新日志' : '查看日志'}</Button>
            {opened && <Switch checked={follow} onChange={setFollow} checkedChildren="每 5 秒刷新" unCheckedChildren="自动刷新关闭"/>}
        </Space>
        {log.error && <Alert type="error" title={log.error.message} description="当前运行可能已被新发布替换，或资产、运维权限及连接状态已变化。"/>}
        {opened && log.data && !log.error && <>
            <Typography.Paragraph type="secondary" style={{marginTop: 8}}>查询时间：{new Date(log.data.observedAt).toLocaleString()}</Typography.Paragraph>
            {log.data.truncated && <Alert type="info" title="日志已截取，仅显示最近内容"/>}
            <pre style={{maxHeight: 300, overflow: 'auto', whiteSpace: 'pre-wrap', overflowWrap: 'anywhere', padding: 12, background: 'rgba(127,127,127,.08)'}}>{log.data.text || '当前启动实例暂无可读取的日志。'}</pre>
        </>}
    </section>;
}
