import { Alert, Typography } from 'antd';

export default function BackendWindowsAgentInstructions({ endpoint }: { endpoint?: string }) {
    const origin = (endpoint || 'https://your-backend.example').replaceAll("'", "''");
    return <>
        <Typography.Title level={5}>Windows Agent 服务（预览）</Typography.Title>
        <Alert type="warning" showIcon title="仅用于隔离测试环境"
            description="本地注册和服务管理命令已提供，真实 LocalSystem 服务生命周期及 Windows 发布控制面仍在验收。这里的服务运行状态不代表 Windows 项目发布功能已全部开放。" />
        <Typography.Paragraph>
            使用本次构建的可信 nt-agent.exe，在管理员 PowerShell 中执行。首次注册使用上方创建的一次性令牌，后端必须提供受 Windows 系统信任的 HTTPS 证书。
            注册令牌从隐藏输入传入程序，不写入命令参数。安装目录固定为本地 NTFS 磁盘下的 NT-PDR-Agent，程序会创建机器私有目录。
        </Typography.Paragraph>
        <pre style={{ whiteSpace: 'pre-wrap' }}>{String.raw`$registration = Read-Host '一次性注册令牌' -AsSecureString
try {
    ([System.Management.Automation.PSCredential]::new('registration', $registration)).GetNetworkCredential().Password |
        & .\nt-agent.exe --windows-service enroll --service-root C:\NT-PDR-Agent --endpoint '${origin}' --name windows-agent --token-file -
    if ($LASTEXITCODE -ne 0) { throw '注册未确认完成，请先在控制中心核实令牌和设备状态' }
} finally {
    if ($registration) { $registration.Dispose() }
}

.\nt-agent.exe --windows-service install --service-root C:\NT-PDR-Agent --config C:\NT-PDR-Agent\agent.json
if ($LASTEXITCODE -ne 0) { throw '服务安装未完成' }
C:\NT-PDR-Agent\nt-agent.exe --windows-service start --service-root C:\NT-PDR-Agent
if ($LASTEXITCODE -ne 0) { throw '服务启动未确认完成' }
C:\NT-PDR-Agent\nt-agent.exe --windows-service status --service-root C:\NT-PDR-Agent`}</pre>
        <Typography.Paragraph>
            注册发生超时或响应异常后不会自动重发。请先在设备列表核实并撤销可能已创建的设备和令牌，再由管理员处理未完成的安装目录。
            服务安装成功后以 LocalSystem 自动启动；设备是否已连接后端，请查看设备列表的在线状态。部署单元仍需单独配置和预置。
        </Typography.Paragraph>
        <Typography.Paragraph>停止和卸载需使用同一安装目录；卸载保留配置与部署数据，设备凭据需在控制中心另行撤销。</Typography.Paragraph>
        <pre style={{ whiteSpace: 'pre-wrap' }}>{String.raw`C:\NT-PDR-Agent\nt-agent.exe --windows-service stop --service-root C:\NT-PDR-Agent
if ($LASTEXITCODE -ne 0) { throw '服务尚未确认停止，不能继续卸载' }
C:\NT-PDR-Agent\nt-agent.exe --windows-service uninstall --service-root C:\NT-PDR-Agent
C:\NT-PDR-Agent\nt-agent.exe --windows-service status --service-root C:\NT-PDR-Agent`}</pre>
    </>;
}
