export default function XiaopMascot({className}: {className?: string}) {
    return <svg className={className} viewBox="0 0 64 64" fill="none" aria-hidden="true" focusable="false">
        <path d="M22 52h20l2 5H20l2-5Z" fill="#C2B9A9" stroke="#847D71" strokeWidth="2"/>
        <rect x="5" y="6" width="54" height="47" rx="12" fill="#F7EFDF" stroke="#8B8477" strokeWidth="2"/>
        <rect x="10" y="11" width="44" height="32" rx="8" fill="#20363B"/>
        <g stroke="#A8F4CB" strokeWidth="3" strokeLinecap="round" strokeLinejoin="round">
            <path d="m18 22 4-4 4 4m11 0 4-4 4 4"/>
            <path d="m18 29 4 3-4 3m10 0h6"/>
        </g>
        <circle cx="48" cy="48" r="2" fill="#C78832"/>
    </svg>;
}
