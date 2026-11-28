import {useState} from 'react';
import {useQuery} from '@tanstack/react-query';
import {Alert, Button, Descriptions, Space, Switch, Tag, Typography} from 'antd';
import {useBackendRuntime} from '@/hook/BackendRuntimeContext';
import {projectReleaseApi} from '@/api/project-release-api';

const states = {active: '运行中', inactive: '已停止', failed: '异常停止'};
const health = {healthy: '检查通过', unhealthy: '检查未通过', not_running: '未运行', not_configured: '未配置健康检查'};
export default function ServiceRuntimePanel({projectId, runId}: {projectId: string; runId: string}) {
    const {account} = useBackendRuntime();
    const [opened, setOpened] = useState(false);
    const [follow, setFollow] = useState(false);
    const query = useQuery({queryKey: ['project-service-runtime', account.id, projectId, runId], queryFn: () => projectReleaseApi.serviceRuntime(projectId, runId), enabled: opened, retry: false, gcTime: 0, refetchInterval: follow ? 10000 : false});
    const state = query.data;
    return <section style={{marginBlock: 16}}>
        <Typography.Title level={5}>服务实际状态</Typography.Title>
        <Typography.Paragraph type="secondary">读取当前版本的运行状态并执行一次健康检查。发布记录表示当时结果，下方显示本次查询时的状态。</Typography.Paragraph>
        <Space wrap>
            <Button loading={query.isFetching} onClick={() => opened ? void query.refetch() : setOpened(true)}>{opened ? '刷新实际状态' : '检查实际状态'}</Button>
            {opened && <Switch checked={follow} onChange={setFollow} checkedChildren="每 10 秒刷新" unCheckedChildren="自动刷新关闭"/>}
        </Space>
        {query.error && <Alert type="error" title={query.error.message} description="本次未能取得有效状态。请检查 Agent 连接、当前权限及服务定义完整性。"/>}
        {opened && state && !query.error && <>
            {!state.startupMatches && <Alert type="warning" title="实际自启动设置与发布配置不一致"/>}
            <Descriptions column={2} style={{marginTop: 12}} items={[
                {key: 'state', label: '实际状态', children: <Tag color={state.activeState === 'active' ? 'green' : 'orange'}>{states[state.activeState]}</Tag>},
                {key: 'health', label: '健康检查', children: health[state.health]},
                {key: 'pid', label: '主进程 PID', children: state.mainPid || '—'},
                {key: 'restart', label: '管理器自动重启次数', children: state.restarts},
                {key: 'enabled', label: '开机启动', children: state.startupEnabled ? '已启用' : '已关闭'},
                {key: 'time', label: '查询时间', children: new Date(state.observedAt).toLocaleString()},
            ]}/>
        </>}
    </section>;
}
