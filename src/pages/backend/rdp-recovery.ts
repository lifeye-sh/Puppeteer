export type RDPDisposition = 'stop' | 'wait' | 'retry';

// The previous audit record is authoritative, even when the browser lost
// the close frame. Never reserve while the old session can still be live.
export async function canReopenRDP(
    lookup: () => Promise<RDPDisposition>,
    signal: AbortSignal,
    wait = waitForRetry,
): Promise<boolean> {
    for (const delay of [0, 250, 750, 2000, 4000, 8000, 16000, 30000]) {
        if (delay) await wait(delay, signal);
        if (signal.aborted) return false;
        const decision = await lookup();
        if (signal.aborted) return false;
        if (decision !== 'wait') return decision === 'retry';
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
