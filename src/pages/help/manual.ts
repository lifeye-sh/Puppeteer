import gettingStarted from '../../../docs/manual/getting-started.md?raw';
import workspace from '../../../docs/manual/workspace.md?raw';
import administration from '../../../docs/manual/administration.md?raw';
import connectivity from '../../../docs/manual/connectivity.md?raw';
import projects from '../../../docs/manual/projects.md?raw';
import projectTargets from '../../../docs/manual/project-targets.md?raw';
import operations from '../../../docs/manual/operations.md?raw';
import maintenance from '../../../docs/manual/maintenance.md?raw';
import legacy from '../../../docs/manual/legacy.md?raw';

interface Section {
    title: string;
    text: string;
}

function readChapters(group: string, markdown: string) {
    // The manual uses level two for chapters and level three for individual tasks.
    return markdown.trim().split(/^## /m).slice(1).map(chapter => {
        const [heading, ...lines] = chapter.split('\n');
        const [intro, ...tasks] = lines.join('\n').split(/^### /m);
        const sections: Section[] = tasks.map(task => {
            const [title, ...body] = task.split('\n');
            return {title: title.trim(), text: body.join('\n').trim()};
        });
        return {group, title: heading.trim(), intro: intro.trim(), sections};
    });
}

export const manual = [
    ...readChapters('快速入门', gettingStarted),
    ...readChapters('工作台与资源', workspace),
    ...readChapters('身份、授权与审计', administration),
    ...readChapters('接入管理', connectivity),
    ...readChapters('项目与发布', projects),
    ...readChapters('项目与发布', projectTargets),
    ...readChapters('自动化与 AI', operations),
    ...readChapters('配置与维护', maintenance),
];

export const legacyManual = readChapters('旧版操作手册', legacy);
