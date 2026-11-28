export type RDPDisposition = 'stop' | 'wait' | 'retry';

type BrowserNetwork = EventTarget & {navigator: Pick<Navigator, 'onLine'>};

function waitForRDPNetwork(signal: AbortSignal, network: BrowserNetwork) {
    if (network.navigator.onLine || signal.aborted) return Promise.resolve();
    return new Promise<void>(resolve => {
        const finish = () => {
            if (!network.navigator.onLine && !signal.aborted) return;
            network.removeEventListener('online', finish);
            signal.removeEventListener('abort', finish);
            resolve();
        };
        network.addEventListener('online', finish);
        signal.addEventListener('abort', finish);
        finish();
    });
}

type RecoveryOptions = {
    network?: BrowserNetwork;
    onOffline?: () => void;
    wait?: typeof waitForRetry;
};

// The previous audit record is authoritative, even when the browser lost
// the close frame. Never reserve while the old session can still be live.
export async function canReopenRDP(
    lookup: () => Promise<RDPDisposition>,
    signal: AbortSignal,
    {network, onOffline, wait = waitForRetry}: RecoveryOptions = {},
): Promise<boolean> {
    for (const delay of [0, 250, 750, 2000, 4000, 8000, 16000, 30000]) {
        if (delay) await wait(delay, signal);
        do {
            if (signal.aborted) return false;
            if (network && !network.navigator.onLine) {
                onOffline?.();
                await waitForRDPNetwork(signal, network);
                if (signal.aborted) return false;
            }
            const decision = await lookup();
            if (signal.aborted) return false;
            if (decision !== 'wait') return decision === 'retry';
            // Losing the network during this request leaves the same poll pending.
        } while (network?.navigator.onLine === false);
    }
    return false;
}

function waitForRetry(delay: number, signal: AbortSignal) {
    return new Promise<void>(resolve => {
        if (signal.aborted) return resolve();
        const finish = () => {
            clearTimeout(timer);
            signal.removeEventListener('abort', finish);
            resolve();
        };
        const timer = setTimeout(finish, delay);
        signal.addEventListener('abort', finish, {once: true});
    });
}

// A short-lived connection must not replenish the automatic retry budget.
export function rdpRetryDelay(used: number) {
    return [1000, 2000, 4000, 8000, 16000][used];
}
