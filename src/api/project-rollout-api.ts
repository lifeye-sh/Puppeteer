import requests from './core/requests';

export interface RolloutStep {planId: string; dependsOn: string[]}
export interface RolloutInput {
    name: string; steps: RolloutStep[]; batchSize: number; failureLimit: number;
    minAvailable: number; trafficMode: 'downtime' | 'external-drain'; idempotencyKey: string;
}
export interface Rollout extends Omit<RolloutInput,'idempotencyKey'> {
    id: string; environmentId: string; state: 'waiting' | 'paused' | 'active' | 'succeeded' | 'aborted';
    version: number; batch: number; reason: string; gateUntil?: string;
}
export interface RolloutTarget {
    planId: string; unitId: string; assetId: string; batch: number; runId?: string; state: string; verified: boolean;
}
export interface RolloutDetail extends Rollout {
    targets: RolloutTarget[];
    events: {action: string; batch: number; createdAt: string; details: {note?: string; healthy?: number; drained?: boolean; priorRunId?: string; runId?: string}}[];
}
export type RolloutAction = 'open' | 'resume' | 'advance' | 'pause' | 'abort';
const options = {errorMode: 'local' as const};
const path = (project: string) => '/projects/'+project+'/rollouts';
export const rolloutApi = {
    list: (project: string) => requests.get<{items: Rollout[]}>(path(project), options),
    detail: (project: string, id: string) => requests.get<RolloutDetail>(path(project)+'/'+id, options),
    create: (project: string, input: RolloutInput) => requests.post<RolloutDetail>(path(project),input,options),
    change: (project: string, id: string, action: RolloutAction, input: {version: number; healthy?: number; drained?: boolean; serving?: boolean; note?: string}) =>
        requests.post<RolloutDetail>(path(project)+'/'+id+'/'+action,input,options),
};
