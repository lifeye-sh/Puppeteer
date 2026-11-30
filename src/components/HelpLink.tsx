import {BookOpen} from 'lucide-react';
import {Link} from 'react-router-dom';
import {useTranslation} from 'react-i18next';

export default function HelpLink({portal = false, label}: {portal?: boolean; label?: string}) {
    const {t} = useTranslation();
    const title = label ?? t('general.help_manual');
    return <Link to={portal ? '/x-help' : '/help'} title={title} aria-label={title}
        style={portal ? {color: 'inherit'} : undefined}
        className="inline-flex shrink-0 items-center gap-1.5 whitespace-nowrap">
        <BookOpen size={17} aria-hidden="true"/>
        <span className="hidden lg:inline">{title}</span>
    </Link>;
}
