import {useQuery, useQueryClient} from '@tanstack/react-query';
import {useBackendRuntime} from '@/hook/BackendRuntimeContext';
import requests from '@/api/core/requests';

type Reference = {key: string; id?: string; status?: string};
export type AccessReceipt = {id: string; status: string};
const uuid = /^[\da-f]{8}(?:-[\da-f]{4}){3}-[\da-f]{12}$/i;

export const accessStatuses: Record<string, string> = {
    pending: '待审批', approved: '已批准', rejected: '已拒绝', cancelled: '已撤销', expired: '已到期',
};

export function lookupAccessSubmission(key: string) {
    return requests.get<AccessReceipt>('/access-requests/submissions/' + key, {errorMode: 'local'}).then(value => {
        if (typeof value?.id !== 'string' || typeof value?.status !== 'string') throw new Error('申请回执不可用');
        return value;
    });
}

/** Only the receipt identifiers and status survive a refresh in this tab. */
export function useAccessSubmission() {
    const {account, runtime} = useBackendRuntime();
    const cache = useQueryClient();
    const queryKey = ['recent-access-submission', runtime.instanceId, account.id];
    const storageKey = queryKey.join(':');
    const read = (): Reference | null => {
        try {
            const value = JSON.parse(sessionStorage.getItem(storageKey) ?? 'null');
            return value && uuid.test(value.key) && (!value.id || uuid.test(value.id)) ? value : null;
        } catch { return null; }
    };
    const {data: reference} = useQuery({queryKey, queryFn: read, initialData: read, staleTime: Infinity});
    function save(value: Reference | null) {
        try {
            if (value) sessionStorage.setItem(storageKey, JSON.stringify(value));
            else sessionStorage.removeItem(storageKey);
        } catch { /* The current tab can still use the in-memory receipt. */ }
        cache.setQueryData(queryKey, value);
    }
    return {reference, save};
}
