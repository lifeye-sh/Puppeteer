import {createContext, useContext} from 'react';
import {Drawer, type DrawerProps} from 'antd';

export const ProjectPanelHost = createContext(false);

/** A top-level project section stays next to the project menu; its detail drawers remain overlays. */
export default function ProjectWorkspacePanel(props: DrawerProps) {
    if (!useContext(ProjectPanelHost)) return <Drawer {...props}/>;
    if (!props.open) return null;
    return <ProjectPanelHost.Provider value={false}>
        <section className="pr-work-card">
            <h2>{props.title}</h2>
            {props.children}
        </section>
    </ProjectPanelHost.Provider>;
}
