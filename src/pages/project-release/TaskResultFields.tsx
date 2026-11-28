import {Button, Descriptions, Form, Input, InputNumber, Space, Typography} from 'antd';
import type {TaskResultContract} from '@/api/project-release-api';

export function TaskResultSummary({contract}: {contract: TaskResultContract}) {
    return <Descriptions bordered column={1} size="small" items={[
        {key: 'codes', label: '成功退出码', children: contract.successExitCodes.join('、')},
        {key: 'files', label: '必需结果文件', children: contract.requiredFiles?.length
            ? <ul>{contract.requiredFiles.map(path => <li key={path}><Typography.Text code>{path}</Typography.Text></li>)}</ul>
            : '无'},
    ]}/>;
}

export default function TaskResultFields({windows, disabled}: {windows: boolean; disabled: boolean}) {
    const max = windows ? 4294967295 : 255;
    return <>
        <Form.List name={['taskResult', 'successExitCodes']}>
            {(fields, {add, remove}) => <>
                <Typography.Paragraph>成功退出码（1 至 16 个）</Typography.Paragraph>
                {fields.map((field, i) => <Space key={field.key} align="baseline">
                    <Form.Item name={field.name} rules={[
                        {required: true, type: 'integer', min: 0, max, message: `请输入 0 至 ${max} 的整数`},
                        ({getFieldValue}) => ({validator: (_, code) => {
                            const codes: number[] = getFieldValue(['taskResult', 'successExitCodes']) ?? [];
                            return codes.filter(item => item === code).length > 1 ? Promise.reject(new Error('退出码重复')) : Promise.resolve();
                        }}),
                    ]}><InputNumber aria-label={`成功退出码 ${i + 1}`} min={0} max={max} precision={0}/></Form.Item>
                    <Button aria-label={`移除退出码 ${i + 1}`} disabled={disabled || fields.length === 1} onClick={() => remove(field.name)}>移除</Button>
                </Space>)}
                <Button disabled={disabled || fields.length >= 16} onClick={() => add()}>添加退出码</Button>
            </>}
        </Form.List>
        <Form.List name={['taskResult', 'requiredFiles']}>
            {(fields, {add, remove}) => <>
                <Typography.Paragraph>必需结果文件（相对于任务工作目录，使用 / 分隔，每项一个具体文件，最多 32 项）</Typography.Paragraph>
                {fields.map((field, i) => <Space key={field.key} align="baseline">
                    <Form.Item name={field.name} rules={[{required: true, whitespace: true, message: '请填写相对文件路径'}]}>
                        <Input aria-label={`结果文件 ${i + 1}`} placeholder="reports/summary.json"/>
                    </Form.Item>
                    <Button aria-label={`移除结果文件 ${i + 1}`} disabled={disabled} onClick={() => remove(field.name)}>移除</Button>
                </Space>)}
                <Button disabled={disabled || fields.length >= 32} onClick={() => add('')}>添加结果文件</Button>
            </>}
        </Form.List>
    </>;
}
