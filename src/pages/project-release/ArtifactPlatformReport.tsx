import {Alert, Table, Tag, Typography} from 'antd';
import type {PlatformFinding, PlatformReport} from '@/api/project-release-api';

const states: Record<string, {label: string; color: string}> = {
    'headers-match': {label: '头信息匹配', color: 'blue'},
    'no-native-evidence': {label: '无原生证据', color: 'default'},
    'needs-review': {label: '需复核', color: 'orange'},
    conflict: {label: '平台冲突', color: 'red'},
};
export default function ArtifactPlatformReport({report, detailed = false}: {report: PlatformReport | null; detailed?: boolean}) {
    const known = report?.version === 1;
    const state = known ? states[report.status] : undefined;
    if (!detailed) return <Tag color={state?.color ?? 'default'}>{state?.label ?? '未检查'}</Tag>;
    return <div style={{marginTop: 12}}>
        <Alert type={report?.status === 'conflict' ? 'error' : 'info'} showIcon
            title={state?.label ?? '未检查：尚无当前版本的文件头报告'}
            description="仅检查 ZIP 内普通文件的 PE/ELF 头，不执行文件。不验证系统库、运行时依赖、签名或资产环境；托管 PE、脚本和静态资源不能据此确认平台。"/>
        {known && <>
            <Typography.Paragraph style={{marginTop: 12}}>扫描 {report.scannedFiles} 个文件；原生头 {report.binaryFiles} 个，需复核 {report.reviewFiles} 个，冲突 {report.conflictFiles} 个。</Typography.Paragraph>
            {report.firstConflict && <Typography.Paragraph type="danger">首个冲突文件：{report.firstConflict}</Typography.Paragraph>}
            {report.findings.length > 0 && <Table<PlatformFinding> size="small" rowKey="path" dataSource={report.findings} pagination={{pageSize: 5, showSizeChanger: false}} scroll={{x: 650}} columns={[
                {title: '文件', dataIndex: 'path', width: 180, ellipsis: true},
                {title: '格式', dataIndex: 'format'},
                {title: '机器架构', dataIndex: 'architecture', render: v => v || '未确定'},
                {title: '检查', dataIndex: 'status', render: v => <Tag color={v === 'conflict' ? 'red' : undefined}>{v === 'conflict' ? '冲突' : v === 'review' ? '需复核' : '已识别'}</Tag>},
                {title: '说明', dataIndex: 'note'},
            ]}/>}
            {report.truncated && <Typography.Paragraph type="secondary">仅展示前 50 条证据，汇总和冲突阻断仍覆盖全部文件。</Typography.Paragraph>}
        </>}
    </div>;
}
