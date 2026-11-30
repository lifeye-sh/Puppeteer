import {useState} from 'react';
import {Alert, Space} from 'antd';
import {useQuery} from '@tanstack/react-query';
import {Link} from 'react-router-dom';
import requests from '@/api/core/requests';
import {useBackendRuntime} from '@/hook/BackendRuntimeContext';

type Notice = {version?: string; notesUrl?: string};

export default function BackendUpdateNotice() {
    const {runtime, account} = useBackendRuntime();
    const storageKey = `nt-update-notice:${runtime.instanceId}:${account.id}`;
    const [dismissed, setDismissed] = useState(() => {
        try { return sessionStorage.getItem(storageKey); } catch { return null; }
    });
    const notice = useQuery({
        queryKey: ['update-notice', runtime.instanceId, account.id, runtime.release],
        queryFn: () => requests.get<Notice>('/account/update-notice', {errorMode: 'silent'}),
        staleTime: 60_000,
        refetchOnMount: 'always',
        refetchInterval: 5 * 60_000,
        retry: false,
    });
    const {version, notesUrl} = notice.data ?? {};
    if (notice.isError || !version || !notesUrl || dismissed === version) return null;

    const canManage = account.type === 'admin' && account.actions?.includes('identity.manage');
    return <Alert key={version} type="info" showIcon role="status" style={{marginBottom: 12}}
        title={<Space wrap>
            <span>系统新版本 {version} 已发布</span>
            <a href={notesUrl} target="_blank" rel="noopener noreferrer">更新说明</a>
            {canManage && <Link to="/system-updates">管理升级</Link>}
        </Space>}
        closable={{'aria-label': '关闭本次版本提醒', onClose: () => {
            setDismissed(version);
            try { sessionStorage.setItem(storageKey, version); } catch { /* In-memory dismissal still applies. */ }
        }}}
    />;
}
