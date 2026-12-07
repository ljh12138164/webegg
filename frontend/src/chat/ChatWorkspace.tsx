import {isValidElement, useCallback, useEffect, useMemo, useRef, useState} from 'react';
import type {ComponentPropsWithoutRef, KeyboardEvent as ReactKeyboardEvent, ReactNode} from 'react';
import ReactMarkdown from 'react-markdown';
import remarkGfm from 'remark-gfm';
import {
    ArchiveConversation,
    ClearConversations,
    ClearGeminiAttachments,
    CreateConversation,
    EditAndResendMessage,
    ForkConversation,
    GetConversation,
    ListConversations,
    ListProjectFiles,
    PickAndImportCodeFolder,
    PickAndUploadFiles,
    RegenerateMessage,
    RenameConversation,
    RestoreConversation,
    SelectGeminiOption,
    SendChatMessage,
    StopGeneration,
    TidyConversations,
    UploadProjectFiles,
} from '../../wailsjs/go/main/App';
import {EventsOn} from '../../wailsjs/runtime/runtime';
import {chat, config, host, main} from '../../wailsjs/go/models';
import {ChatIcon} from './ChatIcon';
import {ChatDropdown} from './ChatDropdown';
import {ModelDropdown} from './ModelDropdown';
import {ToolCard} from './ToolCard';
import './Chat.css';

type Modal = 'delete' | 'archived' | 'clear' | 'rename' | null;

interface SlashCommandItem {
    command: string;
    label: string;
    description: string;
}

const SLASH_COMMANDS: SlashCommandItem[] = [
    {command: '/new', label: '新建会话', description: '清空当前上下文并开启新的独立对话'},
    {command: '/upload', label: '上传文件', description: '选择本地文件并上传到 Gemini 对话附件'},
    {command: '/import', label: '导入代码', description: '扫描代码目录并批量导入主要源码文件'},
    {command: '/quota', label: '查询额度', description: '实时检测当前 Gemini 账号计划与限额状态'},
    {command: '/review', label: '代码审阅模板', description: '填入 Git 状态与差异审阅提示词'},
    {command: '/test', label: '运行测试模板', description: '填入查找并运行项目全量测试的提示词'},
    {command: '/structure', label: '项目概览模板', description: '填入分析仓库结构与核心模块的提示词'},
];

const LAST_PROJECT_KEY = 'webegg-last-project';
function lastConvKey(projectId: string) {
    return `webegg-last-conv:${projectId}`;
}

function readStorage(key: string): string {
    try { return localStorage.getItem(key) || ''; } catch { return ''; }
}

function writeStorage(key: string, value: string) {
    try {
        if (value) localStorage.setItem(key, value);
        else localStorage.removeItem(key);
    } catch {
        // Ignore storage errors in restricted WebViews.
    }
}

function isIMEComposing(event: ReactKeyboardEvent): boolean {
    return event.nativeEvent.isComposing || event.keyCode === 229;
}

function extractNodeText(node: ReactNode): string {
    if (typeof node === 'string' || typeof node === 'number') return String(node);
    if (Array.isArray(node)) return node.map(extractNodeText).join('');
    if (isValidElement<{children?: ReactNode}>(node)) {
        return extractNodeText(node.props.children);
    }
    return '';
}

function detectCodeLanguage(children: ReactNode): string {
    if (isValidElement<{className?: string}>(children)) {
        const cls = children.props.className || '';
        const match = /language-([a-zA-Z0-9_+-]+)/.exec(cls);
        if (match) return match[1];
    }
    return 'code';
}

function quotaSummaryLabel(quota?: host.QuotaInfo): string {
    switch (quota?.status) {
        case 'limited':
            return quota.resetAt ? `已达上限（${quota.resetAt}）` : '已达上限';
        case 'warning':
            return '接近限额';
        case 'ok':
            return '额度正常';
        default:
            return '待检测';
    }
}

export interface ChatWorkspaceProps {
    theme: 'dark' | 'light';
    onThemeChange: () => void;
    onOpenMenu: () => void;
    projects: config.Project[];
    profiles: config.BrowserProfile[];
    activeProfileID: string;
    hostStatus: host.Status;
    autoHideHost: boolean;
    toolCount: number;
    hostBusy: boolean;
    pendingApprovals: main.PendingApproval[];
    onResolveApproval: (request: main.PendingApproval, approved: boolean) => void;
    onAddProject: () => void;
    onLaunchHost: () => void;
    onFocusHost: () => void;
    onHideHost: () => void;
    onReconnectHost: () => void;
    onToggleAutoHide: () => void;
    onSwitchModel: (modelName: string) => void;
    onRefreshModels: () => void;
    onQueryQuota: () => void;
    onSignOut: () => void;
    onCreateProfile: () => void;
    onSwitchProfile: (profileID: string) => void;
    onToggleWebTool: (name: string) => void;
    onCopyText: (value: string, notice: string) => void;
    onRefreshSnapshot: () => void;
}

function hostStateLabel(status: host.Status): string {
    switch (status.state) {
        case 'ready':
            return status.hidden ? 'Gemini 后台运行' : 'Gemini 已就绪';
        case 'needs_login':
            return '等待登录 Google';
        case 'launching':
            return '自动启动中…';
        case 'error':
            return '宿主异常';
        default:
            return '宿主未启动';
    }
}

export function ChatWorkspace({
    theme,
    onThemeChange,
    onOpenMenu,
    projects,
    profiles,
    activeProfileID,
    hostStatus,
    autoHideHost,
    toolCount,
    hostBusy,
    pendingApprovals,
    onResolveApproval,
    onAddProject,
    onLaunchHost,
    onFocusHost,
    onHideHost,
    onReconnectHost,
    onToggleAutoHide,
    onSwitchModel,
    onRefreshModels,
    onQueryQuota,
    onSignOut,
    onCreateProfile,
    onSwitchProfile,
    onToggleWebTool,
    onCopyText,
    onRefreshSnapshot,
}: ChatWorkspaceProps) {
    const providerReady = hostStatus.state === 'ready';
    const needsLogin = hostStatus.state === 'needs_login';
    const launching = hostStatus.state === 'launching';

    const [projectID, setProjectID] = useState(() => {
        const saved = readStorage(LAST_PROJECT_KEY);
        if (saved && projects.some(p => p.id === saved)) return saved;
        return projects[0]?.id || '';
    });
    const [conversationList, setConversationList] = useState<chat.List>(chat.List.createFrom({active: [], archived: []}));
    const [activeID, setActiveID] = useState('');
    const [active, setActive] = useState<chat.Conversation | null>(null);
    const [input, setInput] = useState('');
    const [error, setError] = useState('');
    const [infoNotice, setInfoNotice] = useState('');
    const [sending, setSending] = useState(false);
    const [transferBusy, setTransferBusy] = useState(false);
    const [optionBusy, setOptionBusy] = useState(false);
    const [renderMode, setRenderMode] = useState(true);
    const [modal, setModal] = useState<Modal>(null);
    const [renameDraft, setRenameDraft] = useState('');
    const [editingMsgID, setEditingMsgID] = useState('');
    const [editingDraft, setEditingDraft] = useState('');
    const [hostMenuOpen, setHostMenuOpen] = useState(false);
    const [mentionForceOpen, setMentionForceOpen] = useState(false);
    const [mentionFiles, setMentionFiles] = useState<string[]>([]);
    const [mentionIndex, setMentionIndex] = useState(0);
    const [slashIndex, setSlashIndex] = useState(0);
    const [showScrollBottom, setShowScrollBottom] = useState(false);

    const inputRef = useRef<HTMLTextAreaElement>(null);
    const scrollRef = useRef<HTMLDivElement>(null);
    const endRef = useRef<HTMLDivElement>(null);
    const nearBottomRef = useRef(true);
    const hostMenuRef = useRef<HTMLDivElement>(null);
    const composerRef = useRef<HTMLDivElement>(null);

    const mentionMatch = useMemo(() => /(?:^|\s)@([^\s@]*)$/.exec(input), [input]);
    const mentionOpen = mentionForceOpen || Boolean(mentionMatch);
    const mentionQuery = mentionMatch ? mentionMatch[1] : '';

    const slashMatches = useMemo(() => {
        if (mentionOpen || !input.startsWith('/') || /\s/.test(input)) return [];
        const needle = input.toLowerCase();
        return SLASH_COMMANDS.filter(item => item.command.startsWith(needle));
    }, [input, mentionOpen]);
    const slashOpen = slashMatches.length > 0;

    useEffect(() => {
        setSlashIndex(0);
    }, [slashMatches.length]);

    useEffect(() => {
        setMentionIndex(0);
    }, [mentionFiles.length]);

    useEffect(() => {
        if (!hostMenuOpen) return;
        function onPointerDown(event: PointerEvent) {
            if (!hostMenuRef.current?.contains(event.target as Node)) setHostMenuOpen(false);
        }
        function onKeyDown(event: KeyboardEvent) {
            if (event.key === 'Escape') setHostMenuOpen(false);
        }
        document.addEventListener('pointerdown', onPointerDown);
        document.addEventListener('keydown', onKeyDown);
        return () => {
            document.removeEventListener('pointerdown', onPointerDown);
            document.removeEventListener('keydown', onKeyDown);
        };
    }, [hostMenuOpen]);

    useEffect(() => {
        if (!mentionOpen) return;
        function onPointerDown(event: PointerEvent) {
            if (!composerRef.current?.contains(event.target as Node)) setMentionForceOpen(false);
        }
        document.addEventListener('pointerdown', onPointerDown);
        return () => document.removeEventListener('pointerdown', onPointerDown);
    }, [mentionOpen]);

    useEffect(() => {
        if (!mentionOpen || !projectID) {
            setMentionFiles([]);
            return;
        }
        let cancelled = false;
        const timer = window.setTimeout(() => {
            void ListProjectFiles(projectID, mentionQuery)
                .then(files => {
                    if (!cancelled) setMentionFiles(files || []);
                })
                .catch(() => {
                    if (!cancelled) setMentionFiles([]);
                });
        }, 120);
        return () => {
            cancelled = true;
            window.clearTimeout(timer);
        };
    }, [mentionOpen, mentionQuery, projectID]);

    useEffect(() => {
        if (!modal) return;
        function onKeyDown(event: KeyboardEvent) {
            if (event.key === 'Escape') setModal(null);
        }
        document.addEventListener('keydown', onKeyDown);
        return () => document.removeEventListener('keydown', onKeyDown);
    }, [modal]);

    useEffect(() => {
        if (!infoNotice) return;
        const timer = window.setTimeout(() => setInfoNotice(''), 4000);
        return () => window.clearTimeout(timer);
    }, [infoNotice]);

    useEffect(() => {
        if (projectID && projects.some(project => project.id === projectID)) {
            writeStorage(LAST_PROJECT_KEY, projectID);
            return;
        }
        const saved = readStorage(LAST_PROJECT_KEY);
        const next = (saved && projects.some(project => project.id === saved)) ? saved : (projects[0]?.id || '');
        setProjectID(next);
    }, [projects, projectID]);

    useEffect(() => {
        if (projectID && activeID) {
            writeStorage(lastConvKey(projectID), activeID);
        }
    }, [projectID, activeID]);

    const refreshList = useCallback(async () => {
        if (!projectID) return chat.List.createFrom({active: [], archived: []});
        const list = await ListConversations(projectID);
        setConversationList(list);
        return list;
    }, [projectID]);

    useEffect(() => {
        let cancelled = false;
        async function initialize() {
            if (!projectID) { setConversationList(chat.List.createFrom({active: [], archived: []})); setActive(null); return; }
            setError(''); setInfoNotice(''); setActive(null); setActiveID('');
            try {
                let list = await ListConversations(projectID);
                const savedID = readStorage(lastConvKey(projectID));
                let initialID = list.active.some(c => c.id === savedID) ? savedID : (list.active[0]?.id || '');
                if (!initialID) {
                    const created = await CreateConversation(projectID);
                    initialID = created.id;
                    list = await ListConversations(projectID);
                }
                if (cancelled) return;
                setConversationList(list);
                setActiveID(initialID);
            } catch (reason) { if (!cancelled) setError(String(reason)); }
        }
        void initialize();
        return () => { cancelled = true; };
    }, [projectID]);

    useEffect(() => {
        nearBottomRef.current = true;
        setShowScrollBottom(false);
        if (!activeID) { setActive(null); return; }
        let cancelled = false;
        async function load() {
            try { const conversation = await GetConversation(activeID); if (!cancelled) setActive(conversation); }
            catch (reason) { if (!cancelled) setError(String(reason)); }
        }
        void load();
        const timer = window.setInterval(load, 1000);
        const offUpdate = EventsOn('chat:updated', (...args: unknown[]) => {
            if (args[0] === activeID) void load();
        });
        return () => { cancelled = true; window.clearInterval(timer); offUpdate(); };
    }, [activeID]);

    useEffect(() => {
        if (!nearBottomRef.current) return;
        endRef.current?.scrollIntoView({behavior: 'smooth', block: 'end'});
    }, [active?.messages.length, active?.messages.at(-1)?.content, active?.messages.at(-1)?.thought, active?.messages.at(-1)?.options?.length]);

    function handleMessageScroll() {
        const el = scrollRef.current;
        if (!el) return;
        const nearBottom = el.scrollHeight - el.scrollTop - el.clientHeight < 96;
        nearBottomRef.current = nearBottom;
        setShowScrollBottom(!nearBottom && el.scrollHeight > el.clientHeight + 80);
    }

    function scrollToBottom() {
        nearBottomRef.current = true;
        setShowScrollBottom(false);
        endRef.current?.scrollIntoView({behavior: 'smooth', block: 'end'});
    }

    async function createConversation() {
        if (!projectID) return;
        setError(''); setInfoNotice('');
        try {
            const created = await CreateConversation(projectID);
            await refreshList();
            setActiveID(created.id);
            inputRef.current?.focus();
        } catch (reason) { setError(String(reason)); }
    }

    async function archiveActive() {
        if (!active) return;
        try {
            await ArchiveConversation(active.id);
            const list = await refreshList();
            setActiveID(list.active[0]?.id || '');
            setActive(null);
            setModal(null);
        } catch (reason) { setError(String(reason)); }
    }

    async function restoreConversation(id: string) {
        try {
            const restored = await RestoreConversation(id);
            await refreshList();
            setActiveID(restored.id);
            setModal(null);
        } catch (reason) { setError(String(reason)); }
    }

    async function tidyEmpty() {
        if (!projectID) return;
        try {
            const removed = await TidyConversations(projectID);
            const list = await refreshList();
            if (!list.active.some(item => item.id === activeID)) setActiveID(list.active[0]?.id || '');
            setInfoNotice(removed > 0 ? `已清理 ${removed} 个空会话` : '没有可清理的空会话');
        } catch (reason) { setError(String(reason)); }
    }

    async function clearAll() {
        try {
            const removed = await ClearConversations(projectID);
            setConversationList(chat.List.createFrom({active: [], archived: []}));
            setActive(null); setActiveID(''); setModal(null);
            writeStorage(lastConvKey(projectID), '');
            setInfoNotice(`已清空 ${removed} 条本项目会话记录`);
        } catch (reason) { setError(String(reason)); }
    }

    async function send() {
        const content = input.trim();
        if (!content || !active || sending || !providerReady) return;
        setSending(true); setError(''); setInfoNotice('');
        nearBottomRef.current = true;
        try {
            await SendChatMessage(active.id, content);
            setInput('');
            setMentionForceOpen(false);
            const updated = await GetConversation(active.id);
            setActive(updated);
            await refreshList();
            onRefreshSnapshot();
        } catch (reason) { setError(String(reason)); } finally { setSending(false); inputRef.current?.focus(); }
    }

    async function stopActive() {
        if (!active) return;
        setError('');
        try {
            await StopGeneration(active.id);
            const updated = await GetConversation(active.id);
            setActive(updated);
            await refreshList();
        } catch (reason) { setError(String(reason)); }
    }

    async function regenerateLast() {
        if (!active || !providerReady) return;
        setError('');
        try {
            const updated = await RegenerateMessage(active.id);
            setActive(updated);
            await refreshList();
        } catch (reason) { setError(String(reason)); }
    }

    async function submitEditResend(messageID: string) {
        if (!active || !providerReady) return;
        const next = editingDraft.trim();
        if (!next) return;
        setError('');
        try {
            const updated = await EditAndResendMessage(active.id, messageID, next);
            setEditingMsgID('');
            setEditingDraft('');
            setActive(updated);
            await refreshList();
        } catch (reason) { setError(String(reason)); }
    }

    async function forkAt(messageID: string) {
        if (!active) return;
        setError('');
        try {
            const forked = await ForkConversation(active.id, messageID);
            await refreshList();
            setActiveID(forked.id);
            setInfoNotice('已从该消息创建新分支会话');
        } catch (reason) { setError(String(reason)); }
    }

    async function submitRename() {
        if (!active) return;
        const title = renameDraft.trim();
        if (!title) return;
        setError('');
        try {
            const updated = await RenameConversation(active.id, title);
            setActive(updated);
            await refreshList();
            setModal(null);
        } catch (reason) { setError(String(reason)); }
    }

    async function handlePickUpload() {
        if (!providerReady || transferBusy) return;
        setTransferBusy(true); setError('');
        try {
            const uploaded = await PickAndUploadFiles();
            if (uploaded && uploaded.length > 0) {
                setInfoNotice(`已上传 ${uploaded.length} 个文件到 Gemini 附件区`);
                onRefreshSnapshot();
            }
        } catch (reason) { setError(String(reason)); } finally { setTransferBusy(false); }
    }

    async function handlePickImportFolder() {
        if (!providerReady || transferBusy) return;
        setTransferBusy(true); setError('');
        try {
            const imported = await PickAndImportCodeFolder();
            if (imported && imported.length > 0) {
                setInfoNotice(`已导入 ${imported.length} 个代码文件到 Gemini 附件区`);
                onRefreshSnapshot();
            }
        } catch (reason) { setError(String(reason)); } finally { setTransferBusy(false); }
    }

    async function handleClearAttachments() {
        if (!providerReady || transferBusy) return;
        setTransferBusy(true); setError('');
        try {
            await ClearGeminiAttachments();
            setInfoNotice('已清空 Gemini 输入框附件');
            onRefreshSnapshot();
        } catch (reason) { setError(String(reason)); } finally { setTransferBusy(false); }
    }

    async function handleSelectOption(label: string) {
        if (!active || !providerReady || optionBusy) return;
        setOptionBusy(true); setError('');
        nearBottomRef.current = true;
        try {
            const updated = await SelectGeminiOption(active.id, label);
            setActive(updated);
            await refreshList();
            onRefreshSnapshot();
        } catch (reason) { setError(String(reason)); } finally { setOptionBusy(false); }
    }

    function insertMentionFile(relPath: string) {
        const nextText = mentionMatch
            ? `${input.slice(0, input.length - mentionMatch[1].length)}${relPath} `
            : `${input}${input && !/\s$/.test(input) ? ' ' : ''}@${relPath} `;
        setInput(nextText);
        setMentionForceOpen(false);
        inputRef.current?.focus();
    }

    async function uploadMentionFile(relPath: string) {
        if (!projectID || !providerReady || transferBusy) return;
        setTransferBusy(true); setError('');
        try {
            const uploaded = await UploadProjectFiles(projectID, [relPath]);
            if (uploaded && uploaded.length > 0) {
                setInfoNotice(`已直接上传 ${relPath} 到 Gemini`);
                setMentionForceOpen(false);
                onRefreshSnapshot();
            }
        } catch (reason) { setError(String(reason)); } finally { setTransferBusy(false); }
    }

    function executeSlashCommand(item: SlashCommandItem) {
        setInput('');
        switch (item.command) {
            case '/new':
                void createConversation();
                break;
            case '/upload':
                void handlePickUpload();
                break;
            case '/import':
                void handlePickImportFolder();
                break;
            case '/quota':
                onQueryQuota();
                break;
            case '/review':
                setInput('检查当前 Git 状态和未提交差异，给出代码审阅与潜在风险建议。');
                break;
            case '/test':
                setInput('查找项目的测试入口并运行全部测试，汇总通过与失败结果。');
                break;
            case '/structure':
                setInput('先浏览当前项目结构，梳理核心模块、入口文件与数据流向。');
                break;
            default:
                break;
        }
        inputRef.current?.focus();
    }

    if (!projects.length) return <section className="chat-empty-projects"><span><ChatIcon name="folder" size={26}/></span><h2>先授权一个项目文件夹</h2><p>每个项目都有独立的会话、工具记录和本地历史。</p><button className="chat-primary-button" onClick={onAddProject}><ChatIcon name="plus" size={15}/>添加项目</button></section>;

    const isBusy = Boolean(active?.messages.some(m => m.status === 'queued' || m.status === 'running'));
    const onlyInitialization = active?.messages.length === 1 && active.messages[0].role === 'assistant' && !active.messages[0].content && (active.messages[0].status === 'queued' || active.messages[0].status === 'running');
    const availableModels = hostStatus.models || [];
    const currentModel = hostStatus.currentModel || active?.model || '';
    const hasUserMessage = Boolean(active?.messages.some(m => m.role === 'user'));
    const emptyConvCount = conversationList.active.filter(summary => summary.title === '新会话').length;
    const canTidyEmpty = emptyConvCount > 1 || (emptyConvCount === 1 && conversationList.active.length > 1);
    const showUrgentBanner = !providerReady && !launching;
    const attachments = hostStatus.attachments || [];
    const webTools = hostStatus.webTools || [];

    return <div className="chat-workspace">
        <section className="local-chat-main">
            <header className="local-chat-header">
                <div className="chat-switchers">
                    <button className="chat-menu-trigger" onClick={onOpenMenu} title="打开工作区导航" aria-label="打开工作区导航"><ChatIcon name="grid" size={15}/><span>WebEgg</span></button>
                    <span className="switcher-divider"/>
                    <ChatDropdown icon="folder" label="项目" variant="project" value={projectID} items={projects.map(project => ({id: project.id, label: project.name, detail: project.path}))} onSelect={setProjectID} emptyLabel="选择项目"/>
                    <span className="switcher-divider"/>
                    <ChatDropdown icon="message" label="会话" variant="conversation" value={activeID} items={conversationList.active.map(summary => ({id: summary.id, label: summary.title, detail: relativeTime(summary.updatedAt)}))} onSelect={setActiveID} emptyLabel="没有会话"/>
                    <button className="new-conversation-icon" onClick={createConversation} title="新建会话并自动准备 Gemini 上下文" aria-label="新建会话"><ChatIcon name="plus" size={15}/></button>
                    {active && <button className="tidy-button" onClick={() => { setRenameDraft(active.title); setModal('rename'); }} title="重命名当前会话">重命名</button>}
                    {canTidyEmpty && <button className="tidy-button" onClick={tidyEmpty} title="清理未使用的空会话">清理空会话</button>}
                </div>

                <div className="chat-header-actions">
                    <div className="host-menu-wrap" ref={hostMenuRef}>
                        <button
                            type="button"
                            className={`provider-chip ${providerReady ? (hostStatus.hidden ? 'ready hidden-mode' : 'ready') : needsLogin ? 'login' : launching ? 'launching' : hostStatus.state === 'error' ? 'error' : ''}`}
                            onClick={() => setHostMenuOpen(!hostMenuOpen)}
                            aria-haspopup="menu"
                            aria-expanded={hostMenuOpen}
                            title={hostStatus.error || hostStatus.accountEmail || '查看或管理 Gemini 宿主窗口与多账号'}
                        >
                            <i/>
                            <span>{hostStateLabel(hostStatus)}</span>
                            <ChatIcon name="chevron" size={11}/>
                        </button>

                        {hostMenuOpen && <div className="host-popover" role="menu">
                            <div className="host-popover-info">
                                <div><small>Google 账号</small><strong>{hostStatus.accountEmail || (needsLogin ? '等待完成登录' : '未检测到邮箱')}</strong></div>
                                <div><small>订阅与额度</small><strong>{hostStatus.quota?.plan ? `${hostStatus.quota.plan} · ` : ''}{quotaSummaryLabel(hostStatus.quota)}</strong></div>
                                {hostStatus.quota?.notice && <div className="host-quota-note"><small>额度提示</small><strong>{hostStatus.quota.notice}</strong></div>}
                                <div><small>当前模型</small><strong>{currentModel || '默认'}</strong></div>
                                <div><small>窗口模式</small><strong>{providerReady || needsLogin ? (hostStatus.hidden ? '后台静默运行' : '独立应用窗口') : '未启动'}</strong></div>
                            </div>

                            {profiles.length > 0 && <div className="host-popover-profiles">
                                <div className="host-popover-subhead">
                                    <span>独立 Chrome 账号槽位</span>
                                    <button type="button" onClick={() => { setHostMenuOpen(false); onCreateProfile(); }} disabled={hostBusy}>+ 新建</button>
                                </div>
                                <div className="host-profile-list">
                                    {profiles.map(profile => <button
                                        key={profile.id}
                                        type="button"
                                        className={`host-profile-btn ${profile.id === activeProfileID ? 'active' : ''}`}
                                        onClick={() => {
                                            setHostMenuOpen(false);
                                            if (profile.id !== activeProfileID) onSwitchProfile(profile.id);
                                        }}
                                        disabled={hostBusy}
                                    >
                                        <span><ChatIcon name="user" size={12}/>{profile.name}</span>
                                        <small>{profile.email || '未登录'}</small>
                                    </button>)}
                                </div>
                            </div>}

                            <div className="host-popover-actions">
                                {(hostStatus.state === 'stopped' || hostStatus.state === 'error') ? (
                                    <button type="button" className="primary" onClick={() => { setHostMenuOpen(false); onLaunchHost(); }} disabled={hostBusy}>启动 Gemini 窗口</button>
                                ) : (
                                    <>
                                        <button type="button" onClick={() => { setHostMenuOpen(false); onFocusHost(); }} disabled={hostBusy}>呼出 Gemini 窗口</button>
                                        {!hostStatus.hidden && <button type="button" onClick={() => { setHostMenuOpen(false); onHideHost(); }} disabled={hostBusy}>隐藏到后台运行</button>}
                                    </>
                                )}
                                <button type="button" onClick={() => { setHostMenuOpen(false); onQueryQuota(); }} disabled={hostBusy || !providerReady}>实时查询当前额度</button>
                                <button type="button" onClick={() => { setHostMenuOpen(false); onReconnectHost(); }} disabled={hostBusy}>重新连接 CDP</button>
                                <button type="button" className={`toggle-row ${autoHideHost ? 'active' : ''}`} onClick={() => onToggleAutoHide()} disabled={hostBusy}>
                                    <span>就绪后自动隐藏窗口</span>
                                    <b>{autoHideHost ? '已开启' : '已关闭'}</b>
                                </button>
                                {(providerReady || needsLogin) && (
                                    <button type="button" className="host-popover-danger" onClick={() => { setHostMenuOpen(false); onSignOut(); }} disabled={hostBusy}>
                                        <span>退出当前登录态</span>
                                        <ChatIcon name="logout" size={12}/>
                                    </button>
                                )}
                            </div>
                        </div>}
                    </div>

                    {needsLogin && (
                        <button className="host-action-btn primary" onClick={onFocusHost} disabled={hostBusy}>
                            <ChatIcon name="sparkles" size={13}/>呼出登录
                        </button>
                    )}
                    {(hostStatus.state === 'stopped' || hostStatus.state === 'error') && (
                        <button className="host-action-btn primary" onClick={onLaunchHost} disabled={hostBusy}>
                            <ChatIcon name="sparkles" size={13}/>启动窗口
                        </button>
                    )}

                    <button className={`render-toggle ${renderMode ? 'active' : ''}`} onClick={() => setRenderMode(!renderMode)} title="切换结构化渲染与原始 JSON"><ChatIcon name="code" size={14}/><span>{renderMode ? '渲染' : '原文'}</span></button>
                    <ThemeButton theme={theme} onChange={onThemeChange}/>
                    <button className="header-icon-button" onClick={() => setModal('archived')} title="已删除记录（可恢复）" aria-label="已删除记录"><ChatIcon name="archive" size={15}/>{conversationList.archived.length > 0 && <b>{conversationList.archived.length}</b>}</button>
                    {active && <button className="header-icon-button danger" onClick={() => setModal('delete')} title="删除当前会话（可恢复）" aria-label="删除会话"><ChatIcon name="trash" size={15}/></button>}
                </div>
            </header>

            {showUrgentBanner && <div className={`provider-help ${needsLogin ? 'needs-login' : hostStatus.state === 'error' ? 'is-error' : ''}`}>
                <div className="provider-help-copy">
                    <ChatIcon name="alert" size={15}/>
                    <span>
                        {needsLogin
                            ? <><strong>需要完成 Google 登录</strong> · 请在弹出的 Chrome/Edge 窗口中登录，完成后会自动接管并持久保留登录状态。</>
                            : hostStatus.state === 'error'
                                ? <><strong>Gemini 宿主异常</strong> · {hostStatus.error || '请尝试重新启动或重连窗口。'}</>
                                : <><strong>Gemini 宿主已关闭</strong> · 点击右侧按钮即可重新拉起后台浏览器窗口。</>}
                    </span>
                </div>
                <div className="provider-help-actions">
                    {needsLogin ? (
                        <button className="provider-action-btn" onClick={onFocusHost} disabled={hostBusy}>呼出窗口登录</button>
                    ) : (
                        <button className="provider-action-btn" onClick={onLaunchHost} disabled={hostBusy}>启动 Gemini 窗口</button>
                    )}
                    <button className="provider-action-btn secondary" onClick={onReconnectHost} disabled={hostBusy}>重连</button>
                </div>
            </div>}

            <div className="local-message-scroll" ref={scrollRef} onScroll={handleMessageScroll}>
                <div className="local-message-list">
                    {!active ? <div className="chat-welcome"><span><ChatIcon name="message" size={26}/></span><h2>开始一个项目会话</h2><p>点击上方 + 新建会话，WebEgg 会自动拉起并连接本机 Gemini 窗口。</p><button className="chat-primary-button" onClick={createConversation}><ChatIcon name="plus" size={15}/>新建会话</button></div> : active.messages.length === 0 ? <div className="chat-welcome"><span><ChatIcon name="sparkles" size={27}/></span><h2>这个项目，从哪开始？</h2><p>Gemini 与本地 MCP 进程直连协作，所有文件、Git 与命令都在你的本机完成。输入 / 呼出快捷命令，输入 @ 引用项目文件。</p><div className="prompt-suggestions"><button onClick={() => setInput('先浏览项目结构，告诉我这个项目是做什么的。')}>分析项目结构<ChatIcon name="chevron" size={13}/></button><button onClick={() => setInput('查找项目的测试入口并运行测试，汇总结果。')}>运行项目测试<ChatIcon name="chevron" size={13}/></button><button onClick={() => setInput('检查当前 Git 状态和未提交差异，给出代码审阅建议。')}>审阅当前改动<ChatIcon name="chevron" size={13}/></button></div></div> : onlyInitialization ? <ChatBootState hostStatus={hostStatus} toolCount={toolCount} onLaunchHost={onLaunchHost} onFocusHost={onFocusHost}/> : active.messages.map((message, index) => <MessageView
                        key={message.id}
                        message={message}
                        renderMode={renderMode}
                        isLast={index === active.messages.length - 1}
                        isBusy={isBusy}
                        optionBusy={optionBusy}
                        providerReady={providerReady}
                        editing={editingMsgID === message.id}
                        editingDraft={editingDraft}
                        onStartEdit={() => { setEditingMsgID(message.id); setEditingDraft(message.content); }}
                        onCancelEdit={() => { setEditingMsgID(''); setEditingDraft(''); }}
                        onEditDraftChange={setEditingDraft}
                        onSubmitEdit={() => void submitEditResend(message.id)}
                        onFork={() => void forkAt(message.id)}
                        onRegenerate={() => void regenerateLast()}
                        onSelectOption={label => void handleSelectOption(label)}
                        onCopy={() => onCopyText(message.content, '消息内容已复制')}
                        onCopyCode={code => onCopyText(code, '代码块已复制')}
                    />)}
                    <div ref={endRef}/>
                </div>
                {showScrollBottom && (
                    <button type="button" className="scroll-bottom-btn" onClick={scrollToBottom}>
                        <ChatIcon name="arrowDown" size={13}/>
                        <span>回到底部</span>
                    </button>
                )}
            </div>

            {pendingApprovals.length > 0 && <div className="chat-inline-approvals" role="region" aria-label="待审批高危工具调用">
                {pendingApprovals.map(item => <div className="inline-approval-item" key={item.id}>
                    <div className="inline-approval-copy">
                        <ChatIcon name="alert" size={14}/>
                        <strong>待审批：{item.tool}</strong>
                        <span>{item.summary}</span>
                    </div>
                    <div className="inline-approval-actions">
                        <button type="button" onClick={() => onResolveApproval(item, false)}>拒绝</button>
                        <button type="button" className="primary" onClick={() => onResolveApproval(item, true)}>批准执行</button>
                    </div>
                </div>)}
            </div>}

            <div className="chat-composer-wrap">
                {error && <div className="chat-error" role="alert"><ChatIcon name="alert" size={14}/><span>{error}</span><button onClick={() => setError('')} aria-label="关闭错误提示">×</button></div>}
                {infoNotice && !error && <div className="chat-notice" role="status"><ChatIcon name="check" size={14}/><span>{infoNotice}</span><button onClick={() => setInfoNotice('')} aria-label="关闭提示">×</button></div>}

                <div className={`chat-composer ${!providerReady ? 'disconnected' : ''}`} ref={composerRef}>
                    {slashOpen && <div className="slash-menu" role="listbox" aria-label="快捷指令">
                        <div className="floating-menu-head">快捷斜杠指令 · ↑↓ 选择 · Enter 执行</div>
                        {slashMatches.map((item, idx) => <button
                            key={item.command}
                            type="button"
                            className={`floating-menu-item ${idx === slashIndex ? 'active' : ''}`}
                            onClick={() => executeSlashCommand(item)}
                        >
                            <code>{item.command}</code>
                            <span>{item.label}</span>
                            <small>{item.description}</small>
                        </button>)}
                    </div>}

                    {mentionOpen && <div className="mention-menu" role="listbox" aria-label="引用项目文件">
                        <div className="floating-menu-head">
                            <span>@ 引用项目文件 {mentionQuery ? `(${mentionQuery})` : ''}</span>
                            <button type="button" onClick={() => setMentionForceOpen(false)}>关闭</button>
                        </div>
                        {mentionFiles.length === 0 ? (
                            <div className="floating-menu-empty">未找到匹配的项目文件</div>
                        ) : mentionFiles.map((filePath, idx) => <div key={filePath} className={`mention-row ${idx === mentionIndex ? 'active' : ''}`}>
                            <button type="button" className="mention-insert-btn" onClick={() => insertMentionFile(filePath)}>
                                <ChatIcon name="file" size={12}/>
                                <span>{filePath}</span>
                            </button>
                            <button type="button" className="mention-upload-btn" onClick={() => void uploadMentionFile(filePath)} disabled={!providerReady || transferBusy} title="直接上传到 Gemini 附件">上传</button>
                        </div>)}
                    </div>}

                    {attachments.length > 0 && <div className="attachment-tray">
                        <div className="attachment-list">
                            {attachments.map((name, idx) => <span className="attachment-chip" key={`${name}-${idx}`}>
                                <ChatIcon name="paperclip" size={11}/>
                                <span>{name}</span>
                            </span>)}
                        </div>
                        <button type="button" className="attachment-clear-btn" onClick={() => void handleClearAttachments()} disabled={transferBusy || !providerReady}>清空</button>
                    </div>}

                    <textarea
                        ref={inputRef}
                        value={input}
                        onChange={event => setInput(event.target.value)}
                        onKeyDown={event => {
                            if (slashOpen) {
                                if (event.key === 'ArrowDown') { event.preventDefault(); setSlashIndex(i => (i + 1) % slashMatches.length); return; }
                                if (event.key === 'ArrowUp') { event.preventDefault(); setSlashIndex(i => (i - 1 + slashMatches.length) % slashMatches.length); return; }
                                if (event.key === 'Escape') { event.preventDefault(); setInput(''); return; }
                                if (event.key === 'Enter' && !event.shiftKey && !isIMEComposing(event)) {
                                    event.preventDefault();
                                    executeSlashCommand(slashMatches[slashIndex] || slashMatches[0]);
                                    return;
                                }
                            }
                            if (mentionOpen && mentionFiles.length > 0) {
                                if (event.key === 'ArrowDown') { event.preventDefault(); setMentionIndex(i => (i + 1) % mentionFiles.length); return; }
                                if (event.key === 'ArrowUp') { event.preventDefault(); setMentionIndex(i => (i - 1 + mentionFiles.length) % mentionFiles.length); return; }
                                if (event.key === 'Escape') { event.preventDefault(); setMentionForceOpen(false); return; }
                                if (event.key === 'Enter' && !event.shiftKey && !isIMEComposing(event)) {
                                    event.preventDefault();
                                    insertMentionFile(mentionFiles[mentionIndex] || mentionFiles[0]);
                                    return;
                                }
                            }
                            if (event.key === 'Enter' && !event.shiftKey && !isIMEComposing(event)) {
                                event.preventDefault();
                                void send();
                            }
                        }}
                        placeholder={providerReady ? '给这个项目安排一个任务…（输入 / 呼出指令，@ 引用项目文件）' : launching ? '正在自动连接本机 Gemini 窗口，请稍候…' : needsLogin ? '请在弹出的浏览器窗口中完成 Google 登录…' : '请先点击上方「启动窗口」…'}
                        rows={3}
                        disabled={!active}
                    />

                    <div className="composer-toolbar">
                        <div className="composer-toolbar-left">
                            <button type="button" className="composer-tool-btn" onClick={() => void handlePickUpload()} disabled={!providerReady || transferBusy} title="选择文件上传至 Gemini">
                                <ChatIcon name="paperclip" size={13}/>
                                <span>上传文件</span>
                            </button>
                            <button type="button" className="composer-tool-btn" onClick={() => void handlePickImportFolder()} disabled={!providerReady || transferBusy} title="选择代码目录批量导入到 Gemini">
                                <ChatIcon name="folderCode" size={13}/>
                                <span>导入代码</span>
                            </button>
                            <button type="button" className={`composer-tool-btn ${mentionOpen ? 'active' : ''}`} onClick={() => { setMentionForceOpen(!mentionForceOpen); inputRef.current?.focus(); }} disabled={!projectID} title="浏览并引用或上传当前项目文件">
                                <ChatIcon name="at" size={13}/>
                                <span>项目文件</span>
                            </button>
                            <button type="button" className={`composer-tool-btn ${slashOpen ? 'active' : ''}`} onClick={() => { setInput(slashOpen ? '' : '/'); inputRef.current?.focus(); }} title="查看快捷指令">
                                <ChatIcon name="sliders" size={13}/>
                                <span>指令</span>
                            </button>
                        </div>

                        {webTools.length > 0 && <div className="composer-webtools" aria-label="Gemini 网页端工具开关">
                            {webTools.map(tool => <button
                                key={tool.name}
                                type="button"
                                className={`web-tool-chip ${tool.active ? 'active' : ''}`}
                                onClick={() => onToggleWebTool(tool.name)}
                                disabled={!providerReady || hostBusy}
                                title={`切换 Gemini 网页工具：${tool.name}`}
                            >
                                <span>{tool.name}</span>
                            </button>)}
                        </div>}
                    </div>

                    <div className="composer-bottom">
                        <div className="composer-context">
                            <span title={projects.find(project => project.id === projectID)?.path}><ChatIcon name="folder" size={12}/>{projects.find(project => project.id === projectID)?.name}</span>
                            <ModelDropdown
                                currentModel={currentModel}
                                models={availableModels}
                                providerReady={providerReady}
                                busy={hostBusy}
                                onSwitchModel={onSwitchModel}
                                onRefreshModels={onRefreshModels}
                            />
                            <span className="composer-tools-badge">{toolCount} 项工具</span>
                            {active?.geminiUrl && <span className="composer-thread-badge" title={active.geminiUrl}>已绑定网页线程</span>}
                        </div>
                        <div className="composer-send">
                            {isBusy && <button type="button" className="composer-stop-btn" onClick={() => void stopActive()} title="停止当前生成">停止生成</button>}
                            {!isBusy && hasUserMessage && providerReady && <button type="button" className="composer-regen-btn" onClick={() => void regenerateLast()} title="重新生成最后一条回复">重新生成</button>}
                            <span className="send-shortcut">Enter 发送 · Shift+Enter 换行</span>
                            <button className="composer-submit-btn" onClick={send} disabled={!input.trim() || !active || sending || !providerReady} aria-label="发送消息">{sending ? <span className="tool-spinner"/> : <ChatIcon name="send" size={16}/>}</button>
                        </div>
                    </div>
                </div>
            </div>
        </section>

        {modal && <div className="chat-modal-backdrop" onMouseDown={event => {if (event.target === event.currentTarget) setModal(null);}}>
            <section className="chat-modal" role="dialog" aria-modal="true">
                <button className="chat-modal-close" onClick={() => setModal(null)} aria-label="关闭">×</button>
                {modal === 'delete' && <>
                    <span className="modal-emblem"><ChatIcon name="trash" size={22}/></span><h2>删除这个会话？</h2><p>消息和工具记录会移入「已删除记录」，之后可以完整复活为新会话。</p><div className="modal-actions"><button className="modal-secondary" onClick={() => setModal(null)}>取消</button><button className="modal-danger" onClick={archiveActive}>移入已删除记录</button></div>
                </>}
                {modal === 'rename' && <>
                    <span className="modal-emblem"><ChatIcon name="message" size={22}/></span><h2>重命名会话</h2><p>设置一个清晰的会话标题方便日后检索。</p>
                    <input className="rename-input" value={renameDraft} onChange={e => setRenameDraft(e.target.value)} onKeyDown={e => { if (e.key === 'Enter' && !isIMEComposing(e)) void submitRename(); }} autoFocus/>
                    <div className="modal-actions"><button className="modal-secondary" onClick={() => setModal(null)}>取消</button><button className="modal-primary" onClick={() => void submitRename()}>保存</button></div>
                </>}
                {modal === 'archived' && <>
                    <span className="modal-emblem"><ChatIcon name="archive" size={22}/></span><h2>已删除记录</h2><p>归档保留完整消息和工具历史，可以复活为新会话。</p>
                    <div className="archive-modal-list">{conversationList.archived.map(summary => <div className="archive-modal-row" key={summary.id}><div><strong>{summary.title}</strong><small>{relativeTime(summary.updatedAt)}</small></div><button onClick={() => restoreConversation(summary.id)}><ChatIcon name="restore" size={13}/>复活</button></div>)}{!conversationList.archived.length && <p className="archive-none">暂无已删除记录</p>}</div>
                    <div className="modal-actions"><button className="modal-secondary" onClick={() => setModal(null)}>关闭</button>{conversationList.archived.length > 0 && <button className="modal-danger" onClick={() => setModal('clear')}>清空全部记录</button>}</div>
                </>}
                {modal === 'clear' && <>
                    <span className="modal-emblem danger"><ChatIcon name="alert" size={22}/></span><h2>清空本项目全部会话？</h2><p>当前会话、归档记录和工具历史都会被永久删除，无法恢复。项目文件不受影响。</p><div className="modal-actions"><button className="modal-secondary" onClick={() => setModal('archived')}>返回</button><button className="modal-danger" onClick={clearAll}>永久清空</button></div>
                </>}
            </section>
        </div>}
    </div>;
}

function ChatBootState({hostStatus, toolCount, onLaunchHost, onFocusHost}: {hostStatus: host.Status; toolCount: number; onLaunchHost: () => void; onFocusHost: () => void}) {
    const providerReady = hostStatus.state === 'ready';
    const needsLogin = hostStatus.state === 'needs_login';
    const launching = hostStatus.state === 'launching';
    const hasError = hostStatus.state === 'error';
    const heading = needsLogin
        ? '等待完成 Google 登录'
        : hasError
            ? 'Gemini 宿主启动失败'
            : providerReady
                ? '正在建立 Gemini 协作会话'
                : launching
                    ? '正在自动连接 Gemini 窗口'
                    : '等待启动 Gemini 窗口';
    const detail = needsLogin
        ? '请在弹出的浏览器窗口中登录 Google 账号，登录后将自动接管对话。'
        : hasError
            ? (hostStatus.error || '未能拉起本机 Chrome / Edge 窗口，请重试。')
            : 'WebEgg 会自动拉起本机 Gemini 窗口，新建独立会话并同步本地工具协议。';

    return <div className="chat-boot-state">
        <div className="boot-orb" aria-hidden="true"><span/><ChatIcon name="sparkles" size={25}/></div>
        <span className="boot-kicker">AUTOMATIC WORKSPACE SESSION</span>
        <h2>{heading}</h2>
        <p>{detail}</p>
        <div className="boot-steps">
            <div className={providerReady ? 'done' : 'active'}><span>{providerReady ? <ChatIcon name="check" size={12}/> : <i/>}</span>Gemini 宿主{providerReady ? '已就绪' : needsLogin ? '等待登录' : launching ? '自动连接中' : '未启动'}</div>
            <div className={providerReady ? 'active' : ''}><span>{providerReady ? <i/> : '2'}</span>新建独立网页会话</div>
            <div><span>3</span>同步 {toolCount} 项工具协议</div>
        </div>
        {!providerReady && (needsLogin
            ? <button className="chat-primary-button" onClick={onFocusHost}><ChatIcon name="sparkles" size={14}/>呼出窗口完成登录</button>
            : !launching && <button className="chat-primary-button" onClick={onLaunchHost}><ChatIcon name="sparkles" size={14}/>启动 Gemini 窗口</button>)}
    </div>;
}

function ThemeButton({theme, onChange}: {theme: 'dark' | 'light'; onChange: () => void}) {
    const dark = theme === 'dark';
    return <button className="chat-theme-toggle" onClick={onChange} aria-label={dark ? '切换到日间模式' : '切换到夜间模式'} title={dark ? '切换到日间模式' : '切换到夜间模式'} aria-pressed={dark}>
        <span className="theme-track" aria-hidden="true"><i className="theme-star star-one"/><i className="theme-star star-two"/><span className="theme-thumb"><svg className="sun-icon" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.8" strokeLinecap="round"><circle cx="12" cy="12" r="3.5"/><path d="M12 2v2M12 20v2M2 12h2M20 12h2M4.9 4.9l1.4 1.4M17.7 17.7l1.4 1.4M19.1 4.9l-1.4 1.4M6.3 17.7l-1.4 1.4"/></svg><svg className="moon-icon" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.8" strokeLinecap="round" strokeLinejoin="round"><path d="M20 15.2A8.5 8.5 0 0 1 8.8 4 8.5 8.5 0 1 0 20 15.2Z"/></svg></span></span>
    </button>;
}

function MessageView({
    message,
    renderMode,
    isLast,
    isBusy,
    optionBusy,
    providerReady,
    editing,
    editingDraft,
    onStartEdit,
    onCancelEdit,
    onEditDraftChange,
    onSubmitEdit,
    onFork,
    onRegenerate,
    onSelectOption,
    onCopy,
    onCopyCode,
}: {
    message: chat.Message;
    renderMode: boolean;
    isLast: boolean;
    isBusy: boolean;
    optionBusy: boolean;
    providerReady: boolean;
    editing: boolean;
    editingDraft: string;
    onStartEdit: () => void;
    onCancelEdit: () => void;
    onEditDraftChange: (value: string) => void;
    onSubmitEdit: () => void;
    onFork: () => void;
    onRegenerate: () => void;
    onSelectOption: (label: string) => void;
    onCopy: () => void;
    onCopyCode: (code: string) => void;
}) {
    const [thoughtOpen, setThoughtOpen] = useState(false);

    if (message.role === 'tool') return <ToolCard message={message} renderMode={renderMode}/>;
    if (message.role === 'user') {
        return <article className="local-user-message">
            <div className="user-message-col">
                {message.attachments && message.attachments.length > 0 && (
                    <div className="user-attachments">
                        {message.attachments.map((name, idx) => <span key={`${name}-${idx}`}><ChatIcon name="paperclip" size={11}/>{name}</span>)}
                    </div>
                )}
                {editing ? (
                    <div className="user-edit-box">
                        <textarea
                            value={editingDraft}
                            onChange={e => onEditDraftChange(e.target.value)}
                            onKeyDown={e => {
                                if (e.key === 'Escape') { onCancelEdit(); }
                                if (e.key === 'Enter' && (e.ctrlKey || e.metaKey) && !isIMEComposing(e)) { e.preventDefault(); onSubmitEdit(); }
                            }}
                            rows={3}
                            autoFocus
                        />
                        <div className="user-edit-actions">
                            <button type="button" onClick={onCancelEdit}>取消</button>
                            <button type="button" className="primary" onClick={onSubmitEdit} disabled={!editingDraft.trim() || !providerReady}>保存并重发</button>
                        </div>
                    </div>
                ) : (
                    <div className="user-bubble">{message.content}</div>
                )}
                <div className="message-hover-actions user">
                    {!editing && <button type="button" onClick={onCopy}>复制</button>}
                    {!editing && <button type="button" onClick={onStartEdit} disabled={!providerReady}>编辑重发</button>}
                    <button type="button" onClick={onFork}>分支</button>
                </div>
            </div>
            <span>你</span>
        </article>;
    }
    const waiting = !message.content && !message.thought && (message.status === 'queued' || message.status === 'running');
    const failed = message.status === 'error';
    const options = message.options || [];

    const markdownComponents = {
        pre: ({children, ...rest}: ComponentPropsWithoutRef<'pre'>) => {
            const lang = detectCodeLanguage(children);
            const rawCode = extractNodeText(children).replace(/\n$/, '');
            return <div className="md-code-block">
                <div className="md-code-head">
                    <span>{lang}</span>
                    <button type="button" className="md-code-copy" onClick={() => onCopyCode(rawCode)}>
                        <ChatIcon name="copy" size={12}/>
                        <span>复制代码</span>
                    </button>
                </div>
                <pre {...rest}>{children}</pre>
            </div>;
        },
    };

    return <article className={`local-assistant-message ${failed ? 'error' : ''}`}>
        <span className="assistant-avatar"><ChatIcon name="sparkles" size={15}/></span>
        <div className="assistant-content">
            <div className="assistant-meta">
                <strong>Gemini</strong>
                {message.model && <em title={message.accountEmail || undefined}>{message.model}</em>}
                <span>{message.status === 'queued' ? '排队中' : message.status === 'running' ? '正在回复' : failed ? '失败' : '已完成'}</span>
            </div>

            {message.thought && <div className="thought-box">
                <button type="button" className="thought-toggle" onClick={() => setThoughtOpen(!thoughtOpen)} aria-expanded={thoughtOpen}>
                    <ChatIcon name="brain" size={13}/>
                    <span>{thoughtOpen ? '收起思考过程' : '查看思考过程'}</span>
                    <ChatIcon name="chevron" size={11}/>
                </button>
                {thoughtOpen && <div className="thought-body">{message.thought}</div>}
            </div>}

            {waiting ? (
                <div className="assistant-thinking"><i/><i/><i/><span>{message.status === 'queued' ? '等待 Gemini 宿主处理任务' : '正在生成回复'}</span></div>
            ) : message.content && (
                renderMode ? (
                    <div className="markdown-body">
                        <ReactMarkdown remarkPlugins={[remarkGfm]} components={markdownComponents}>{message.content}</ReactMarkdown>
                        {message.status === 'running' && <span className="stream-cursor"/>}
                    </div>
                ) : (
                    <pre className="raw-assistant">{message.content}</pre>
                )
            )}

            {options.length > 0 && <div className="prompt-options" role="group" aria-label="Gemini 可选建议">
                {options.map((opt, idx) => <button
                    key={`${opt.label}-${idx}`}
                    type="button"
                    className="prompt-option-btn"
                    onClick={() => onSelectOption(opt.label)}
                    disabled={!providerReady || isBusy || optionBusy}
                >
                    <strong>{opt.label}</strong>
                    {opt.description && <small>{opt.description}</small>}
                </button>)}
            </div>}

            {!waiting && message.status !== 'running' && message.status !== 'queued' && (
                <div className="message-hover-actions">
                    {message.content && <button type="button" onClick={onCopy}>复制</button>}
                    {isLast && !isBusy && providerReady && <button type="button" onClick={onRegenerate}>{failed ? '重试' : '重新生成'}</button>}
                    <button type="button" onClick={onFork}>从此分支</button>
                </div>
            )}
        </div>
    </article>;
}

function relativeTime(value: string | number | Date): string {
    const date = new Date(value);
    const diff = Date.now() - date.getTime();
    if (diff < 60_000) return '刚刚';
    if (diff < 3_600_000) return `${Math.floor(diff / 60_000)} 分钟前`;
    if (diff < 86_400_000) return `${Math.floor(diff / 3_600_000)} 小时前`;
    return date.toLocaleDateString('zh-CN', {month: '2-digit', day: '2-digit'});
}
