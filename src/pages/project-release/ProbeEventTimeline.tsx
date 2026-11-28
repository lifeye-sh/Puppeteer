import {Timeline, Typography} from 'antd';
import type {ProbeEvent} from '@/api/project-release-api';

function describe(event: ProbeEvent): {title: string; description: string; color: string} {
    switch (event.reason) {
        case 'reservation_released': return {title: '人工核对后解除占用', description: '原始结果仍为未知；不代表远端已停止或探测成功。', color: 'blue'};
        case 'cancelled_before_dispatch': return {title: '发送前取消', description: '未发送请求，已释放资产占用。', color: 'gray'};
        case 'queue_expired': return {title: '等待开始超时', description: '记录已取消，已释放资产占用。', color: 'gray'};
        case 'cancel_requested_after_dispatch': return {title: '发送后停止等待', description: '结果转为未知；此时保留占用，不确认远端停止。', color: 'orange'};
        case 'dispatch_result_unknown': return {title: '探测结果无法确认', description: '通信中断或执行期限已过；此时保留资产占用。', color: 'orange'};
        case 'restored_requires_review': return event.toState === 'cancelled' ? {title: '恢复后取消待开始记录', description: '未重新发送请求，已释放资产占用。', color: 'gray'} : {title: '恢复后转为未知', description: '未恢复执行；此时保留占用，等待人工核对。', color: 'orange'};
        case 'probe_failed': return {title: '探测失败', description: '收到执行端失败回执，已释放资产占用。', color: 'red'};
        case 'permission_denied': return {title: '执行端拒绝探测权限', description: '收到失败回执，已释放资产占用。', color: 'red'};
        case 'unsupported': return {title: '执行端不支持此次探测', description: '收到失败回执，已释放资产占用。', color: 'red'};
    }
    if (event.fromState === '' && event.toState === 'queued') return {title: '创建探测记录', description: '等待手动开始，已保留资产占用。', color: 'blue'};
    if (event.toState === 'running') return {title: '开始发送探测请求', description: '已保存本次请求；不代表执行端已接收或完成。', color: 'blue'};
    if (event.toState === 'succeeded') return {title: '只读探测完成', description: '已接收并校验回执；不代表满足部署条件。', color: 'green'};
    return {title: '状态变化', description: `${event.fromState || '新建'} → ${event.toState}`, color: 'gray'};
}

export default function ProbeEventTimeline({events}: {events: ProbeEvent[]}) {
    return <section style={{marginTop: 24}} aria-label="探测事件历史">
        <Typography.Title level={5}>事件历史</Typography.Title>
        <Typography.Paragraph type="secondary">按事件记录顺序展示，仅包含状态变化，不包含远端程序输出。</Typography.Paragraph>
        <Timeline items={events.map(event => {
            const item = describe(event);
            return {key: event.sequence, color: item.color, content: <>
                <Typography.Text strong>{event.sequence}. {item.title}</Typography.Text>
                <div><Typography.Text type="secondary">{new Date(event.createdAt).toLocaleString()}</Typography.Text></div>
                <Typography.Paragraph style={{marginBottom: 0}}>{item.description}</Typography.Paragraph>
            </>};
        })}/>
    </section>;
}
