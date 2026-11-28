import {Button, Form, Input, InputNumber, Select, Space, Typography} from 'antd';
import type {ComposeService} from '@/api/project-release-api';

export function defaultComposeService(name = 'app'): ComposeService {
    return {name, image: '', command: [], uid: 1000, gid: 1000, memoryMiB: 128, cpuPercent: 100, pids: 64, restart: 'on-failure', ports: []};
}
export default function ComposeConfigFields({disabled}: {disabled: boolean}) {
    return <>
        <Typography.Paragraph type="secondary">镜像需固定到完整 SHA-256 摘要。容器以非 root 身份运行，系统盘只读；临时数据可写入 /tmp。端口只填写需要对外提供服务的映射。</Typography.Paragraph>
        <Form.List name={['deployment', 'compose', 'services']}>{(services, {add, remove}) => <>
            {services.map(service => <div key={service.key} style={{border: '1px solid #ddd', padding: 16, marginBottom: 16}}>
                <Form.Item name={[service.name, 'name']} label="容器服务名称" rules={[{required: true, pattern: /^[a-z][a-z0-9-]{0,62}$/}]}><Input/></Form.Item>
                <Form.Item name={[service.name, 'image']} label="固定镜像" rules={[{required: true, max: 512, pattern: /^[a-z0-9.:-]+\/[a-z0-9._/-]+@sha256:[a-f0-9]{64}$/, message: '填写 registry/repository@sha256:摘要'}]}><Input placeholder="docker.io/library/node@sha256:…"/></Form.Item>
                <Space wrap align="start">
                    <Form.Item name={[service.name, 'uid']} label="运行 UID" rules={[{required: true}]}><InputNumber min={1} max={2147483647} precision={0}/></Form.Item>
                    <Form.Item name={[service.name, 'gid']} label="运行 GID" rules={[{required: true}]}><InputNumber min={1} max={2147483647} precision={0}/></Form.Item>
                    <Form.Item name={[service.name, 'memoryMiB']} label="内存上限 MiB" rules={[{required: true}]}><InputNumber min={16} max={1048576} precision={0}/></Form.Item>
                    <Form.Item name={[service.name, 'cpuPercent']} label="CPU 上限 %（100 = 1 核）" rules={[{required: true}]}><InputNumber min={1} max={6400} precision={0}/></Form.Item>
                    <Form.Item name={[service.name, 'pids']} label="进程数上限" rules={[{required: true}]}><InputNumber min={1} max={4096} precision={0}/></Form.Item>
                </Space>
                <Form.Item name={[service.name, 'restart']} label="自动重启" rules={[{required: true}]}><Select options={['no', 'on-failure', 'always', 'unless-stopped'].map(value => ({value, label: value}))}/></Form.Item>
                <Typography.Paragraph>启动命令与参数（留空使用镜像默认值，每项独立传入）</Typography.Paragraph>
                <Form.List name={[service.name, 'command']}>{(args, actions) => <>
                    {args.map(arg => <Space key={arg.key} align="baseline">
                        <Form.Item name={[arg.name]} rules={[{max: 2048}, ...(arg.name === 0 ? [{required: true}] : [])]}><Input style={{width: 340}} aria-label={'启动参数 ' + (arg.name + 1)}/></Form.Item>
                        <Button disabled={disabled} onClick={() => actions.remove(arg.name)}>移除</Button>
                    </Space>)}
                    <div><Button disabled={disabled || args.length >= 64} onClick={() => actions.add('')}>添加命令 / 参数</Button></div>
                </>}</Form.List>
                <Typography.Paragraph style={{marginTop: 16}}>端口映射（可选，默认仅本机可访问）</Typography.Paragraph>
                <Form.List name={[service.name, 'ports']}>{(ports, actions) => <>
                    {ports.map(port => <Space key={port.key} align="baseline" wrap>
                        <Form.Item name={[port.name, 'hostIP']} label="监听 IPv4" rules={[{required: true}]}><Input/></Form.Item>
                        <Form.Item name={[port.name, 'published']} label="资产端口" rules={[{required: true}]}><InputNumber min={1} max={65535} precision={0}/></Form.Item>
                        <Form.Item name={[port.name, 'target']} label="容器端口" rules={[{required: true}]}><InputNumber min={1} max={65535} precision={0}/></Form.Item>
                        <Form.Item name={[port.name, 'protocol']} label="协议" rules={[{required: true}]}><Select style={{width: 90}} options={['tcp', 'udp'].map(value => ({value, label: value}))}/></Form.Item>
                        <Button disabled={disabled} onClick={() => actions.remove(port.name)}>移除</Button>
                    </Space>)}
                    <Button disabled={disabled || ports.length >= 16} onClick={() => actions.add({hostIP: '127.0.0.1', published: 8080, target: 8080, protocol: 'tcp'})}>添加端口映射</Button>
                </>}</Form.List>
                <div style={{marginTop: 16}}><Button danger disabled={disabled || services.length <= 1} onClick={() => remove(service.name)}>移除容器服务</Button></div>
            </div>)}
            <Button disabled={disabled || services.length >= 16} onClick={() => add(defaultComposeService('app-' + (services.length + 1)))}>添加容器服务（最多 16 个）</Button>
        </>}</Form.List>
    </>;
}
