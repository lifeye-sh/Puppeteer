export type InstallerJournal = {
    assetId: string;
    product: string;
    scope: string;
    action: string;
    state: string;
    expectedVersion: string;
    previousVersion?: string | null;
    detectedVersion?: string | null;
    absenceConfirmed?: boolean;
    rebootRequestedAt?: string;
};

const statuses: Record<string, string> = {
    running: '安装程序运行中', failed_to_start: '启动失败', reboot_pending: '等待重启复核',
    verifying: '等待检测', succeeded: '复核成功', failed: '安装程序失败', detection_failed: '检测不符',
    recovered_by_detection: '中断后经检测恢复', manual_required: '已交接，等待人工操作',
    manual_verified: '已检测到目标安装版本', manual_cancelled: '已取消人工交接',
};

export function describeInstallerObservation(journal: InstallerJournal) {
    let status = statuses[journal.state] ?? journal.state;
    let target = journal.expectedVersion || '未记录';
    let detection = journal.detectedVersion || '未报告检测版本';
    if (journal.action === 'uninstall') {
        target = journal.expectedVersion ? `移除 ${journal.expectedVersion}` : '未记录待卸载版本';
        switch (journal.state) {
            case 'manual_required':
            case 'manual_cancelled':
                status = journal.state === 'manual_required' ? '等待人工卸载' : '已取消人工卸载交接';
                if (journal.detectedVersion) detection = `交接时 ${journal.detectedVersion}`;
                break;
            case 'manual_verified':
                if (journal.absenceConfirmed === true && journal.detectedVersion === null) {
                    status = '已确认卸载';
                    detection = '无安装登记';
                } else {
                    status = '卸载结果待核实';
                }
                break;
        }
    }
    return {status, target, detection};
}
