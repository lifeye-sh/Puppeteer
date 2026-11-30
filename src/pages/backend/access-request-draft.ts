export type RequestableAsset = {id: string; name: string; scopeId: string; scopeName: string; maxMinutes: number};

export function isAccessRequestPrompt(text: string) {
    const request = text.trim();
    const namesResource = /(?:访问|权限|主机|资产|服务器)/.test(request)
        || /申请\s*[a-z][a-z\d_.-]*[-.][a-z\d_.-]+\s*[\d一二两三四五六七八九十]+\s*(?:个)?(?:小时|分钟)/i.test(request);
    return /^(?:小P[，,\s]*)?(?:请)?(?:帮我|替我|我要|我想|我需要)(?:提交|办理)?申请/i.test(request)
        && namesResource
        && !/[?？]|怎么申请|如何申请/.test(request);
}

/** Fill only unambiguous fields; the applicant reviews the native form before submission. */
export function prepareAccessRequest(text: string, resources: RequestableAsset[]) {
    const reasonMatch = /(?:事由|理由|原因|用途)[：:\s]*(?:是|为)?\s*|(?:用于|用来)/.exec(text);
    const request = reasonMatch ? text.slice(0, reasonMatch.index) : text;
    const reason = reasonMatch ? text.slice(reasonMatch.index + reasonMatch[0].length).trim() : undefined;
    const matches = resources.filter(resource => {
        if (!resource.name.trim()) return false;
        const escaped = resource.name.replace(/[.*+?^${}()|[\]\\]/g, '\\$&');
        return new RegExp('(?<![a-z0-9_.-])' + escaped + '(?![a-z0-9_.-])', 'i').test(request);
    });
    const numbers: Record<string, number> = {一:1, 二:2, 两:2, 三:3, 四:4, 五:5, 六:6, 七:7, 八:8, 九:9, 十:10};
    const durations = [...request.matchAll(/(?<![\d.零一二两三四五六七八九十百千万半负-])(\d+|[一二两三四五六七八九十])\s*(?:个)?(小时|分钟)/g)];
    let durationMinutes: number | undefined;
    if (durations.length === 1 && !/(?:半|刻钟|天|[~～至到]\s*\d)/.test(request)) {
        const [, amount, unit] = durations[0];
        durationMinutes = (numbers[amount] ?? Number(amount)) * (unit === '小时' ? 60 : 1);
    }
    const match = matches.length === 1 ? matches[0] : undefined;
    return {target: match && match.id + ':' + match.scopeId, reason, durationMinutes};
}
