export type DesktopSize = {width: number; height: number};

const sameSize = (a?: DesktopSize, b?: DesktopSize) =>
    a?.width === b?.width && a?.height === b?.height;

// A framebuffer update can change the local display scale. Only a change to the
// visible viewport may negotiate a new remote desktop.
export function watchRDPSize(initial: DesktopSize | undefined, resize: (size: DesktopSize) => void) {
    let visible = initial;
    let connected = false;
    let pending: ReturnType<typeof setTimeout> | undefined;

    function schedule() {
        clearTimeout(pending);
        const size = visible;
        if (connected && size && !sameSize(initial, size)) {
            pending = setTimeout(() => resize(size), 1000);
        }
    }

    return {
        observe(size?: DesktopSize) {
            if (sameSize(size, visible)) return;
            visible = size;
            schedule();
        },
        firstFrame() {
            if (connected) return;
            connected = true;
            schedule();
        },
        matches(size: DesktopSize) {
            return sameSize(size, visible);
        },
        dispose() {
            connected = false;
            clearTimeout(pending);
        },
    };
}
