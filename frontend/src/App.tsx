import {useCallback, useEffect, useState} from 'react';
import type {ReactNode} from 'react';
import './App.css';
import {ChatWorkspace} from './chat/ChatWorkspace';
import {UsageCharts} from './components/UsageCharts';
import {
    AddProject,
    CopyText,
    CreateAndSwitchProfile,
    DeleteProfile,
    FocusGeminiWindow,
    GetSnapshot,
    HideGeminiWindow,
    LaunchGeminiHost,
    QueryQuota,
    ReconnectGeminiHost,
    RefreshHostMetadata,
    RemoveProject,
    RenameProfile,
    ResolveApproval,
    SetAutomationMode,
    SetAutoHideHost,
    SetToolCallLimit,
    SignOutGemini,
    SwitchGeminiModel,
    SwitchGeminiThinkingLevel,
    SwitchProfile,
    ToggleGeminiWebTool,
} from '../wailsjs/go/main/App';
import {EventsOn} from '../wailsjs/runtime/runtime';
import {config, host, main} from '../wailsjs/go/models';

type Tab = 'chats' | 'overview' | 'projects' | 'tools';
type Theme = 'dark' | 'light';
type IconName = 'grid' | 'folder' | 'tools' | 'plus' | 'trash' | 'shield' | 'check' | 'alert' | 'arrow' | 'browser' | 'clock' | 'code' | 'terminal' | 'search' | 'git' | 'zap' | 'activity' | 'close' | 'chevron' | 'message' | 'file' | 'sparkles' | 'user' | 'logout';

const EMPTY_SNAPSHOT = main.Snapshot.createFrom({
    service: {running: false, url: 'http://127.0.0.1:8787/mcp'},
    extension: {connected: false},
    provider: {connected: false},
    host: {state: 'stopped', profileId: 'default', models: [], thinkingLevels: [], quota: {}, webTools: [], attachments: []},
    activity: {},
    projects: [],
    profiles: [],
    activeProfileId: 'default',
    tokenConfigured: false,
    automationMode: 'automatic',
    toolCallLimit: 0,
    autoHideHost: true,
    pendingApprovals: [],
    usage: {conversations: 0, archivedCount: 0, messages: 0, toolCalls: 0, promptChars: 0, responseChars: 0, estimatedTokens: 0, errorCount: 0, tools: [], categories: [], days: [], models: [], accounts: []},
    toolCount: 0,
});

const NAV_ITEMS: {id: Tab; label: string; icon: IconName}[] = [
    {id: 'chats', label: '对话', icon: 'message'},
    {id: 'overview', label: '概览与用量', icon: 'grid'},
    {id: 'projects', label: '项目', icon: 'folder'},
    {id: 'tools', label: '工具与策略', icon: 'tools'},
];

const PAGE_COPY: Record<Tab, {title: string; description: string}> = {
    chats: {title: '项目对话', description: '每个项目独立会话，工具与结果在本地清晰呈现。'},
    overview: {title: '工作区概览与模型用量', description: '实时查看账号额度、各模型消耗、滚动窗口统计与自动宿主状态。'},
    projects: {title: '项目授权', description: '文件工具只能在显式授权的目录边界内工作。'},
    tools: {title: '工具、多账号与策略', description: '管理本地审批规则、多账号独立浏览器、窗口后台行为与 MCP 工具。'},
};

const TOOL_GROUPS: {title: string; icon: IconName; tone: string; tools: {name: string; description: string}[]}[] = [
    {title: '项目与目录', icon: 'folder', tone: 'lime', tools: [
        {name: 'webegg_project_list', description: '发现授权项目'}, {name: 'webegg_project_info', description: '项目元数据'},
        {name: 'webegg_directory_list', description: '浏览目录结构'}, {name: 'webegg_directory_create', description: '创建单个目录'},
        {name: 'webegg_directory_delete', description: '删除空目录'},
    ]},
    {title: '文件读取', icon: 'file', tone: 'blue', tools: [
        {name: 'webegg_file_stat', description: '元数据与哈希'}, {name: 'webegg_file_read', description: '有界文本读取'},
    ]},
    {title: '文件编辑', icon: 'code', tone: 'cyan', tools: [
        {name: 'webegg_file_create', description: '创建完整文件'}, {name: 'webegg_file_write', description: '原子覆盖与备份'},
        {name: 'webegg_file_patch', description: '唯一匹配补丁'}, {name: 'webegg_file_delete', description: '备份后安全删除'},
        {name: 'webegg_file_move', description: '移动或重命名'}, {name: 'webegg_file_copy', description: '复制文本文件'},
    ]},
    {title: '搜索', icon: 'search', tone: 'violet', tools: [
        {name: 'webegg_glob', description: '递归文件模式匹配'}, {name: 'webegg_grep', description: '项目正则内容搜索'},
    ]},
    {title: 'Git', icon: 'git', tone: 'amber', tools: [
        {name: 'webegg_git_status', description: '分支与工作区状态'}, {name: 'webegg_git_diff', description: '安全只读差异'},
        {name: 'webegg_git_log', description: '最近提交记录'}, {name: 'webegg_git_branches', description: '本地分支列表'},
        {name: 'webegg_git_show', description: '单次提交统计'},
    ]},
    {title: '执行', icon: 'terminal', tone: 'lime', tools: [
        {name: 'webegg_shell_run', description: '受控短时 Shell 命令'}, {name: 'webegg_shell_start', description: '启动后台服务器'},
        {name: 'webegg_process_list', description: '后台进程状态'}, {name: 'webegg_process_logs', description: '读取进程日志'},
        {name: 'webegg_process_stop', description: '停止进程树'}, {name: 'webegg_project_script', description: 'npm / pnpm 构建测试'},
    ]},
];

function Icon({name, size = 18}: {name: IconName; size?: number}) {
    const paths: Record<IconName, ReactNode> = {
        grid: <><rect x="3" y="3" width="7" height="7" rx="2"/><rect x="14" y="3" width="7" height="7" rx="2"/><rect x="3" y="14" width="7" height="7" rx="2"/><rect x="14" y="14" width="7" height="7" rx="2"/></>,
        folder: <path d="M3 7a2 2 0 0 1 2-2h5l2 2h7a2 2 0 0 1 2 2v8a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2Z"/>,
        tools: <><path d="m14.7 6.3 3-3a4 4 0 0 1-5 5l-6.4 6.4a2.1 2.1 0 0 0 3 3l6.4-6.4a4 4 0 0 1 5-5l-3 3Z"/></>,
        plus: <path d="M12 5v14M5 12h14"/>,
        trash: <><path d="M4 7h16M9 7V4h6v3M7 7l1 13h8l1-13M10 11v5M14 11v5"/></>,
        shield: <><path d="M12 22s8-4 8-10V5l-8-3-8 3v7c0 6 8 10 8 10Z"/><path d="m9 12 2 2 4-4"/></>,
        check: <path d="m5 12 4 4L19 6"/>,
        alert: <><path d="M12 3 2.8 19h18.4ZM12 9v4M12 17h.01"/></>,
        arrow: <path d="M5 12h14M14 7l5 5-5 5"/>,
        browser: <><rect x="3" y="4" width="18" height="16" rx="3"/><path d="M3 9h18M7 6.5h.01M10 6.5h.01"/></>,
        clock: <><circle cx="12" cy="12" r="9"/><path d="M12 7v5l3 2"/></>,
        code: <><path d="m8 9-4 3 4 3M16 9l4 3-4 3M14 5l-4 14"/></>,
        terminal: <><rect x="3" y="4" width="18" height="16" rx="2"/><path d="m7 9 3 3-3 3M13 15h4"/></>,
        search: <><circle cx="10.5" cy="10.5" r="6.5"/><path d="m16 16 4 4"/></>,
        git: <><circle cx="6" cy="5" r="2"/><circle cx="18" cy="6" r="2"/><circle cx="6" cy="19" r="2"/><path d="M6 7v10M8 10c4 0 4-2 8-2"/></>,
        zap: <path d="m13 2-9 12h7l-1 8 9-12h-7Z"/>,
        activity: <path d="M3 12h4l2-7 4 14 2-7h6"/>,
        close: <path d="m6 6 12 12M18 6 6 18"/>,
        chevron: <path d="m9 6 6 6-6 6"/>,
        message: <path d="M20 15a3 3 0 0 1-3 3H9l-5 3v-6a3 3 0 0 1-1-2V6a3 3 0 0 1 3-3h11a3 3 0 0 1 3 3Z"/>,
        file: <><path d="M6 2h8l4 4v16H6Z"/><path d="M14 2v5h5M9 12h6M9 16h6"/></>,
        sparkles: <><path d="m12 3 1.5 4.5L18 9l-4.5 1.5L12 15l-1.5-4.5L6 9l4.5-1.5ZM19 15l.8 2.2L22 18l-2.2.8L19 21l-.8-2.2L16 18l2.2-.8Z"/></>,
        user: <><circle cx="12" cy="8" r="4"/><path d="M4 20c0-3.5 3.6-6 8-6s8 2.5 8 6"/></>,
        logout: <><path d="M9 21H5a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2h4"/><path d="m16 17 5-5-5-5M21 12H9"/></>,
    };
    return <svg className="icon" width={size} height={size} viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.75" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">{paths[name]}</svg>;
}

function Brand({compact = false}: {compact?: boolean}) {
    return <div className={`brand ${compact ? 'compact' : ''}`}>
        <div className="brand-symbol" aria-hidden="true"><svg viewBox="0 0 32 32" fill="none"><path d="M16 4C10.7 4 6 11.1 6 18a10 10 0 0 0 20 0C26 11.1 21.3 4 16 4Z" stroke="currentColor" strokeWidth="1.8"/><path d="M11 17c.3-3.1 1.8-6.1 4-7.8" stroke="currentColor" strokeWidth="1.8" strokeLinecap="round"/></svg></div>
        {!compact && <div><strong>WebEgg</strong><span>LOCAL AI CONTROL</span></div>}
    </div>;
}

function ModeControl({mode, onChange, limit, onLimitChange, busy}: {mode: string; onChange: (mode: string) => void; limit: number; onLimitChange: (limit: number) => void; busy: boolean}) {
    const automatic = mode === 'automatic';
    return <div className="mode-control">
        <div className="segmented" role="group" aria-label="工具执行模式">
            <button className={automatic ? 'active' : ''} onClick={() => onChange('automatic')} disabled={busy} aria-pressed={automatic}><Icon name="zap" size={14}/>全自动</button>
            <button className={!automatic ? 'active approval' : ''} onClick={() => onChange('approval')} disabled={busy} aria-pressed={!automatic}><Icon name="shield" size={14}/>需批准</button>
        </div>
        <p>{automatic ? '所有工具自动执行，适合受信任的连续编程任务。' : '读取自动执行，高危操作由你在本地逐项批准。'}</p>
        <div className="limit-control"><label htmlFor={`call-limit-${automatic ? 'auto' : 'approval'}`}>连续调用熔断</label><select id={`call-limit-${automatic ? 'auto' : 'approval'}`} value={limit} onChange={event => onLimitChange(Number(event.target.value))} disabled={busy}><option value={0}>不限次数</option><option value={20}>20 次</option><option value={50}>50 次</option><option value={100}>100 次</option><option value={200}>200 次</option></select></div>
    </div>;
}

function ApprovalCenter({items, onResolve, busy}: {items: main.PendingApproval[]; onResolve: (item: main.PendingApproval, approved: boolean) => void; busy: boolean}) {
    if (!items.length) return null;
    return <section className="approval-center">
        <div className="approval-title"><span className="approval-icon"><Icon name="alert"/></span><div><h2>等待你的决定</h2><p>操作尚未执行 · 批准后自动继续</p></div><span className="count-badge">{items.length}</span></div>
        <div className="approval-items">{items.map(item => <article className="approval-item" key={item.id}>
            <div><strong>{item.summary}</strong><code>{item.tool}</code></div>
            <div className="approval-buttons"><button className="btn small ghost" onClick={() => onResolve(item, false)} disabled={busy}>拒绝</button><button className="btn small primary" onClick={() => onResolve(item, true)} disabled={busy}>批准执行</button></div>
        </article>)}</div>
    </section>;
}

function App() {
    const [theme, setTheme] = useState<Theme>(() => {
        try { return localStorage.getItem('webegg-theme') === 'light' ? 'light' : 'dark'; } catch { return 'dark'; }
    });
    const [snapshot, setSnapshot] = useState<main.Snapshot>(EMPTY_SNAPSHOT);
    const [activeTab, setActiveTab] = useState<Tab>('chats');
    const [loading, setLoading] = useState(true);
    const [busy, setBusy] = useState('');
    const [error, setError] = useState('');
    const [notice, setNotice] = useState('');
    const [navOpen, setNavOpen] = useState(false);
    const [newProfileName, setNewProfileName] = useState('');
    const [confirmDialog, setConfirmDialog] = useState<{title: string; message: string; confirmLabel: string; danger?: boolean; onConfirm: () => void} | null>(null);

    const refresh = useCallback(async (clearError = true) => {
        try {
            const current = await GetSnapshot();
            setSnapshot(current);
            if (clearError) setError('');
            return current;
        } catch (reason) {
            setError(String(reason));
        } finally {
            setLoading(false);
        }
    }, []);

    useEffect(() => {
        document.documentElement.style.colorScheme = theme;
        document.documentElement.dataset.theme = theme;
        try { localStorage.setItem('webegg-theme', theme); } catch { /* WebView storage may be unavailable in private mode. */ }
    }, [theme]);

    useEffect(() => {
        void refresh();
        const timer = window.setInterval(() => void refresh(false), 3000);
        const offHost = EventsOn('host:status', () => {
            void refresh(false);
        });
        return () => { window.clearInterval(timer); offHost(); };
    }, [refresh]);

    useEffect(() => {
        if (!navOpen && !confirmDialog) return;
        function onKeyDown(event: KeyboardEvent) {
            if (event.key !== 'Escape') return;
            if (confirmDialog) setConfirmDialog(null);
            else if (navOpen) setNavOpen(false);
        }
        document.addEventListener('keydown', onKeyDown);
        return () => document.removeEventListener('keydown', onKeyDown);
    }, [navOpen, confirmDialog]);

    useEffect(() => {
        if (!notice) return;
        const timer = window.setTimeout(() => setNotice(''), 4000);
        return () => window.clearTimeout(timer);
    }, [notice]);

    async function run(action: string, task: () => Promise<void>) {
        setBusy(action); setError(''); setNotice('');
        try { await task(); } catch (reason) { setError(String(reason)); } finally { setBusy(''); }
    }
    async function addProject(): Promise<config.Project | null> {
        let created: config.Project | null = null;
        await run('project', async () => {
            const project = await AddProject() as config.Project | null;
            await refresh();
            if (project) {
                created = project;
                setNotice(`已授权项目「${project.name}」`);
            }
        });
        return created;
    }
    function removeProject(project: config.Project) {
        setConfirmDialog({title: `移除「${project.name}」？`, message: '只会移除项目的授权记录，不会删除任何本地文件。', confirmLabel: '移除授权', danger: true, onConfirm: () => {
            void run(`remove:${project.id}`, async () => { await RemoveProject(project.id); await refresh(); setNotice(`已移除项目「${project.name}」`); });
        }});
    }
    function copy(value: string, message: string) { void run('copy', async () => { await CopyText(value); setNotice(message); }); }
    function changeAutomationMode(mode: string) {
        if (mode === snapshot.automationMode) return;
        if (mode === 'automatic') {
            setConfirmDialog({title: '开启全自动执行？', message: '文件修改、删除和 Shell 命令将不再逐次请求本地批准。请仅在信任当前任务和项目时使用。', confirmLabel: '开启全自动', danger: true, onConfirm: () => applyAutomationMode(mode)});
            return;
        }
        applyAutomationMode(mode);
    }
    function applyAutomationMode(mode: string) {
        void run('mode', async () => { await SetAutomationMode(mode); await refresh(); setNotice(mode === 'automatic' ? '已切换为全自动执行' : '已切换为本地批准模式'); });
    }
    function changeToolCallLimit(limit: number) {
        void run('call-limit', async () => { await SetToolCallLimit(limit); await refresh(); setNotice(limit === 0 ? '已取消连续调用次数限制' : `连续调用熔断已设为 ${limit} 次`); });
    }
    function resolveApproval(request: main.PendingApproval, approved: boolean) {
        void run(`approval:${request.id}`, async () => { await ResolveApproval(request.id, approved); await refresh(); setNotice(approved ? '已批准，Gemini 将自动继续' : '已拒绝这次操作'); });
    }
    function launchHost() {
        void run('host-launch', async () => {
            const status = await LaunchGeminiHost();
            await refresh();
            if (status.state === 'needs_login') setNotice('请在弹出的浏览器窗口中完成 Google 登录');
            else if (status.state === 'ready') setNotice('Gemini 宿主窗口已就绪');
        });
    }
    function reconnectHost() {
        void run('host-reconnect', async () => {
            const status = await ReconnectGeminiHost();
            await refresh();
            if (status.state === 'needs_login') setNotice('检测到浏览器处于 Google 登录页，请完成登录');
            else if (status.state === 'ready') setNotice('已重新连接到 Gemini 宿主窗口');
        });
    }
    function focusHostWindow() {
        void run('host-focus', async () => { await FocusGeminiWindow(); await refresh(); });
    }
    function hideHostWindow() {
        void run('host-hide', async () => { await HideGeminiWindow(); await refresh(); setNotice('Gemini 窗口已隐藏到后台继续运行'); });
    }
    function toggleAutoHideHost() {
        const next = !snapshot.autoHideHost;
        void run('host-autohide', async () => {
            await SetAutoHideHost(next);
            await refresh();
            setNotice(next ? '已开启就绪后自动隐藏 Gemini 窗口' : '已关闭自动隐藏 Gemini 窗口');
        });
    }
    function refreshModels() {
        void run('host-models', async () => { await RefreshHostMetadata(); await refresh(); setNotice('已同步 Gemini 模型与账号状态'); });
    }
    function switchModel(modelName: string) {
        void run('host-switch-model', async () => {
            const status = await SwitchGeminiModel(modelName);
            await refresh();
            setNotice(`已切换模型为 ${status.currentModel || modelName}`);
        });
    }
    function switchThinkingLevel(level: string) {
        void run('host-switch-thinking', async () => {
            const status = await SwitchGeminiThinkingLevel(level);
            await refresh();
            setNotice(`已切换思考程度为 ${status.currentThinkingLevel || level}`);
        });
    }
    async function queryQuota() {
        await run('host-quota', async () => {
            const report = await QueryQuota();
            const current = await refresh();
            if (!current?.host || current.host.profileId !== snapshot.host?.profileId ||
                current.host.accountEmail?.toLowerCase() !== report.accountEmail?.toLowerCase()) return;
            const q = report.quota;
            const label = q?.plan || 'Gemini';
            const state = q?.status === 'limited' ? '已达额度上限' : q?.status === 'warning' ? '接近限额' : q?.status === 'ok' ? '未检测到限额' : '未识别额度状态';
            const usageParts: string[] = [];
            if (q?.hasCurrent) usageParts.push(`当前 ${q.currentPercent}%`);
            if (q?.hasWeekly) usageParts.push(`每周 ${q.weeklyPercent}%`);
            const usageText = usageParts.length ? ` · ${usageParts.join(' · ')}` : '';
            setNotice(`${label} · ${state}${usageText}${q?.resetAt ? `（恢复 ${q.resetAt}）` : ''}`);
        });
    }
    function toggleWebTool(toolName: string) {
        void run('host-webtool', async () => {
            await ToggleGeminiWebTool(toolName);
            await refresh();
            setNotice(`已切换网页工具「${toolName}」`);
        });
    }
    function signOutCurrentAccount() {
        setConfirmDialog({
            title: '退出当前 Gemini 登录态？',
            message: '将清理当前独立浏览器配置下的 Google 登录 Cookie，并弹出登录窗口重新扫码或输入账号密码。不影响其他已创建的独立账号配置。',
            confirmLabel: '确认退出登录',
            danger: true,
            onConfirm: () => {
                void run('host-signout', async () => {
                    await SignOutGemini();
                    await refresh();
                    setNotice('已退出当前登录态，请在弹出的窗口登录新账号');
                });
            },
        });
    }
    function createProfile(name?: string) {
        void run('host-profile-create', async () => {
            const targetName = (name ?? newProfileName).trim();
            await CreateAndSwitchProfile(targetName);
            setNewProfileName('');
            await refresh();
            setNotice('已创建并切换到新的独立浏览器账号窗口');
        });
    }
    function switchProfile(profileID: string) {
        void run('host-profile-switch', async () => {
            await SwitchProfile(profileID);
            await refresh();
            setNotice('已切换独立浏览器账号窗口');
        });
    }
    function renameProfile(profile: config.BrowserProfile) {
        const nextName = window.prompt('输入新的账号显示名称：', profile.name);
        if (!nextName || !nextName.trim()) return;
        void run(`profile-rename:${profile.id}`, async () => {
            await RenameProfile(profile.id, nextName.trim());
            await refresh();
            setNotice(`已将账号重命名为「${nextName.trim()}」`);
        });
    }
    function deleteProfile(profile: config.BrowserProfile) {
        setConfirmDialog({
            title: `删除账号配置「${profile.name}」？`,
            message: '将移除该账号配置记录并切回默认账号；本地聊天记录与授权项目不受影响。',
            confirmLabel: '确认删除',
            danger: true,
            onConfirm: () => {
                void run(`profile-del:${profile.id}`, async () => {
                    await DeleteProfile(profile.id);
                    await refresh();
                    setNotice(`已删除账号配置「${profile.name}」`);
                });
            },
        });
    }

    const serviceRunning = snapshot.service.running;
    const hostStatus: host.Status = snapshot.host || host.Status.createFrom({state: 'stopped', models: [], quota: {}, webTools: [], attachments: []});
    const providerReady = hostStatus.state === 'ready';
    const needsLogin = hostStatus.state === 'needs_login';
    const launching = hostStatus.state === 'launching';
    const lastSeen = hostStatus.lastSeen || snapshot.provider?.lastSeen;
    const activity = snapshot.activity?.tool;
    const activityTime = snapshot.activity?.time;
    const pageCopy = PAGE_COPY[activeTab];
    const accountEmail = hostStatus.accountEmail?.trim().toLowerCase();
    const activeAccountStats = accountEmail ? snapshot.usage.accounts?.find(a =>
        a.accountEmail.trim().toLowerCase() === accountEmail
    ) : undefined;
    const liveQuota = providerReady ? hostStatus.quota : undefined;

    return <div className="app-layout" data-theme={theme} data-view={activeTab === 'chats' ? 'chat' : 'page'}>
        {activeTab !== 'chats' && <aside className="sidebar">
            <div className="sidebar-brand"><Brand/></div>
            <nav className="main-nav" aria-label="主导航">
                <span className="nav-label">工作台</span>
                {NAV_ITEMS.map(item => <button key={item.id} className={activeTab === item.id ? 'active' : ''} onClick={() => setActiveTab(item.id)} title={item.label} aria-current={activeTab === item.id ? 'page' : undefined} aria-label={item.label}>
                    <Icon name={item.icon}/><span>{item.label}</span>
                    {item.id === 'tools' && snapshot.pendingApprovals.length > 0 && <b>{snapshot.pendingApprovals.length}</b>}
                    {activeTab === item.id && <i/>}
                </button>)}
            </nav>
            <div className="sidebar-spacer"/>
            <button className="sidebar-mode" onClick={() => setActiveTab('tools')}>
                <span className={`mode-orb ${snapshot.automationMode}`}><Icon name={snapshot.automationMode === 'automatic' ? 'zap' : 'shield'} size={15}/></span>
                <span><strong>{snapshot.automationMode === 'automatic' ? '全自动执行' : '本地批准模式'}</strong><small>点击调整执行策略</small></span><Icon name="chevron" size={14}/>
            </button>
            <div className="sidebar-footer"><span>WebEgg v0.9.9</span><span>WINDOWS</span></div>
        </aside>}

        <div className={`app-body ${activeTab === 'chats' ? 'chat-full' : ''}`}>
            {activeTab !== 'chats' && <header className="topbar">
                <div className="breadcrumb"><span>WEBEGG</span><Icon name="chevron" size={12}/><strong>{pageCopy.title}</strong></div>
                <div className="topbar-status">
                    <ThemeToggle theme={theme} onChange={() => setTheme(theme === 'dark' ? 'light' : 'dark')}/>
                    {hostStatus.state === 'stopped' || hostStatus.state === 'error' ? (
                        <button className="btn primary small" onClick={launchHost} disabled={Boolean(busy)}><Icon name="browser" size={14}/>启动 Gemini</button>
                    ) : launching ? (
                        <button className="btn ghost small" disabled><Icon name="browser" size={14}/>启动中…</button>
                    ) : (
                        <>
                            <button className="btn secondary small" onClick={focusHostWindow} disabled={Boolean(busy)}><Icon name="browser" size={14}/>呼出窗口</button>
                            {!hostStatus.hidden && <button className="btn ghost small" onClick={hideHostWindow} disabled={Boolean(busy)}>隐藏后台</button>}
                        </>
                    )}
                    <span className={`status-chip ${providerReady ? 'online' : needsLogin ? 'login' : hostStatus.state === 'error' ? 'offline' : ''}`}><i/>{providerReady ? (hostStatus.hidden ? '后台静默中' : 'Gemini 已就绪') : needsLogin ? '等待登录' : launching ? '自动连接中' : '未启动'}</span>
                </div>
            </header>}

            <main className={`page-content ${activeTab === 'chats' ? 'chat-mode' : ''}`}>
                {activeTab !== 'chats' && <div className="page-heading"><div><h1>{pageCopy.title}</h1><p>{pageCopy.description}</p></div>
                    {activeTab === 'projects' && <button className="btn primary" onClick={addProject} disabled={Boolean(busy)}><Icon name="plus" size={16}/>添加项目</button>}
                    {activeTab === 'overview' && <div className="heading-actions"><button className="btn secondary" onClick={queryQuota} disabled={Boolean(busy) || !providerReady}><Icon name="activity" size={15}/>立即查询额度</button><button className="btn primary" onClick={() => setActiveTab('chats')}>返回对话<Icon name="arrow" size={15}/></button></div>}
                </div>}

                {(error || snapshot.service.error) && <div className="system-alert" role="alert"><Icon name="alert"/><span>{error || snapshot.service.error}</span></div>}
                {notice && <div className="toast" role="status"><span><Icon name="check" size={15}/>{notice}</span><button aria-label="关闭通知" onClick={() => setNotice('')}><Icon name="close" size={14}/></button></div>}

                <div className={`tab-page ${activeTab === 'chats' ? 'chat-tab-page' : ''}`} key={activeTab}>
                    {activeTab === 'chats' && <ChatWorkspace
                        theme={theme}
                        onThemeChange={() => setTheme(theme === 'dark' ? 'light' : 'dark')}
                        onOpenMenu={() => setNavOpen(true)}
                        projects={snapshot.projects}
                        profiles={snapshot.profiles}
                        activeProfileID={snapshot.activeProfileId}
                        hostStatus={hostStatus}
                        autoHideHost={snapshot.autoHideHost}
                        toolCount={snapshot.toolCount}
                        hostBusy={busy.startsWith('host-')}
                        activeAccountStats={activeAccountStats}
                        usage={snapshot.usage}
                        pendingApprovals={snapshot.pendingApprovals}
                        onResolveApproval={resolveApproval}
                        onAddProject={addProject}
                        onLaunchHost={launchHost}
                        onFocusHost={focusHostWindow}
                        onHideHost={hideHostWindow}
                        onReconnectHost={reconnectHost}
                        onToggleAutoHide={toggleAutoHideHost}
                        onSwitchModel={switchModel}
                        onSwitchThinkingLevel={switchThinkingLevel}
                        onRefreshModels={refreshModels}
                        onQueryQuota={queryQuota}
                        onSignOut={signOutCurrentAccount}
                        onCreateProfile={() => createProfile()}
                        onSwitchProfile={switchProfile}
                        onToggleWebTool={toggleWebTool}
                        onCopyText={(value, message) => copy(value, message)}
                        onRefreshSnapshot={() => void refresh(false)}
                    />}

                    {activeTab === 'overview' && <>
                        <section className="metric-grid">
                            <Metric icon="browser" label="Gemini 自动宿主" value={providerReady ? (hostStatus.hidden ? '后台静默运行' : '已自动连接') : needsLogin ? '等待 Google 登录' : launching ? '正在启动…' : hostStatus.state === 'error' ? '启动异常' : '已关闭'} detail={lastSeen ? `最近活跃 ${formatTime(lastSeen)}` : (hostStatus.accountEmail || '自动拉起本机浏览器')} active={providerReady}/>
                            <Metric icon="sparkles" label="当前模型与套餐" value={hostStatus.currentModel || '默认模型'} detail={liveQuota?.plan ? `${liveQuota.plan}${hostStatus.accountEmail ? ` · ${hostStatus.accountEmail}` : ''}` : (hostStatus.accountEmail || `${hostStatus.models?.length || 0} 个可用模型`)} active={Boolean(hostStatus.currentModel)}/>
                            <Metric icon="user" label="独立浏览器账号" value={`${snapshot.profiles.length} 个配置`} detail={`当前：${snapshot.profiles.find(p => p.id === snapshot.activeProfileId)?.name || '默认账号'}`}/>
                            <Metric icon="activity" label="最近工具调用" value={activity ? activity.replace('webegg_', '') : '暂无调用'} detail={activityTime ? formatTime(activityTime) : `${snapshot.toolCount} 项本地 MCP 工具就绪 (${serviceRunning ? '在线' : '离线'})`} active={Boolean(activity)}/>
                        </section>

                        <section className="panel quota-panel">
                            <PanelHeader
                                icon="user"
                                title="账号额度监测与多账号快速切换"
                                subtitle={hostStatus.accountEmail ? `当前登录 ${hostStatus.accountEmail}` : '登录后自动识别账号、订阅等级与网页限额横幅'}
                                action={<div className="quota-panel-actions">
                                    <button className="btn secondary small" onClick={queryQuota} disabled={Boolean(busy) || !providerReady}>查询额度</button>
                                    <button className="btn ghost small" onClick={signOutCurrentAccount} disabled={Boolean(busy) || (!providerReady && !needsLogin)}>退出当前登录</button>
                                </div>}
                            />
                            <div className="quota-body">
                                <div className="quota-status-row">
                                    <div className={`quota-pill ${liveQuota?.status || 'unknown'}`}>
                                        <strong>{liveQuota?.plan || '未识别套餐'}</strong>
                                        <span>{liveQuota?.status === 'limited' ? '已触及限额' : liveQuota?.status === 'warning' ? '额度告警' : liveQuota?.status === 'ok' ? '未检测到限额' : providerReady ? '未识别额度状态' : '宿主未连接'}</span>
                                        {liveQuota?.resetAt && <small>恢复时间：{liveQuota.resetAt}</small>}
                                        {liveQuota?.updatedText && <small>{liveQuota.updatedText}</small>}
                                        {liveQuota?.checkedAt && <small>检测时间：{formatTime(liveQuota.checkedAt)}</small>}
                                    </div>
                                    {liveQuota?.notice && <p className="quota-notice">{liveQuota.notice}</p>}
                                    {(liveQuota?.hasCurrent || liveQuota?.hasWeekly || liveQuota?.extraUsage) && (
                                        <div className="quota-bars-grid">
                                            {liveQuota.hasCurrent && (
                                                <div className="quota-bar-card">
                                                    <div className="quota-bar-head"><span>当前用量</span><strong>{liveQuota.currentPercent}%</strong></div>
                                                    <div className="quota-bar-track"><i style={{width: `${Math.max(0, Math.min(100, liveQuota.currentPercent))}%`}}/></div>
                                                    {liveQuota.currentResetAt && <small>{liveQuota.currentResetAt}</small>}
                                                </div>
                                            )}
                                            {liveQuota.hasWeekly && (
                                                <div className="quota-bar-card">
                                                    <div className="quota-bar-head"><span>每周限额</span><strong>{liveQuota.weeklyPercent}%</strong></div>
                                                    <div className="quota-bar-track"><i style={{width: `${Math.max(0, Math.min(100, liveQuota.weeklyPercent))}%`}}/></div>
                                                    {liveQuota.weeklyResetAt && <small>{liveQuota.weeklyResetAt}</small>}
                                                </div>
                                            )}
                                            {liveQuota.extraUsage && (
                                                <div className="quota-bar-card">
                                                    <div className="quota-bar-head"><span>额外用量</span><strong>{liveQuota.extraUsage}</strong></div>
                                                </div>
                                            )}
                                        </div>
                                    )}
                                    <div className="quota-window-metrics">
                                        <div><span>近 3 小时发送</span><strong>{activeAccountStats?.messages3h ?? 0}</strong></div>
                                        <div><span>24 小时发送</span><strong>{activeAccountStats?.messages24h ?? 0}</strong></div>
                                        <div><span>24 小时工具</span><strong>{activeAccountStats?.toolCalls24h ?? 0}</strong></div>
                                        <div><span>近 7 天总消息</span><strong>{activeAccountStats?.messages7d ?? 0}</strong></div>
                                    </div>
                                </div>
                                {hostStatus.models && hostStatus.models.length > 0 && (
                                    <div className="quota-model-chips">
                                        {hostStatus.models.map(m => (
                                            <span key={m.name} className={`quota-model-chip ${m.disabled ? 'disabled' : m.selected ? 'active' : ''}`}>
                                                <b>{m.name}</b>
                                                <small>{m.disabled ? (m.disabledReason || '不可用') : m.selected ? '当前使用' : '可用'}</small>
                                            </span>
                                        ))}
                                    </div>
                                )}
                                <div className="profile-quick-bar">
                                    <span>切换独立账号：</span>
                                    {snapshot.profiles.map(p => (
                                        <button
                                            key={p.id}
                                            type="button"
                                            className={`profile-pill ${p.id === snapshot.activeProfileId ? 'active' : ''}`}
                                            onClick={() => { if (p.id !== snapshot.activeProfileId) switchProfile(p.id); }}
                                            disabled={Boolean(busy)}
                                            title={p.email || p.name}
                                        >
                                            <span>{p.name}</span>
                                            {p.email && <small>{p.email.split('@')[0]}</small>}
                                        </button>
                                    ))}
                                    <button type="button" className="profile-pill add" onClick={() => createProfile()} disabled={Boolean(busy)}>+ 新建独立账号</button>
                                </div>
                            </div>
                        </section>

                        <UsageCharts usage={snapshot.usage} hostStatus={hostStatus}/>

                        <ApprovalCenter items={snapshot.pendingApprovals} onResolve={resolveApproval} busy={Boolean(busy)}/>

                        <section className="panel recent-panel"><PanelHeader icon="folder" title="最近项目" subtitle="快速查看已授权的本地工作区" action={<button className="text-action" onClick={() => setActiveTab('projects')}>管理全部项目<Icon name="arrow" size={14}/></button>}/>
                            {snapshot.projects.length ? <div className="recent-projects">{snapshot.projects.slice(0, 3).map(project => <button className="recent-project" key={project.id} onClick={() => setActiveTab('chats')}><span className="file-icon"><Icon name="folder"/></span><span><strong>{project.name}</strong><small>{project.path}</small></span><Icon name="chevron" size={15}/></button>)}</div> : <EmptyState compact title="还没有授权项目" text="添加目录后，Gemini 才能开始本地编程协作。" action="添加第一个项目" onAction={addProject}/>}
                        </section>
                    </>}

                    {activeTab === 'projects' && <section className="panel projects-workspace">
                        <PanelHeader icon="folder" title="授权目录" subtitle={`${snapshot.projects.length} 个项目 · 物理路径仅用于本地执行`} action={<span className="soft-badge"><Icon name="shield" size={13}/>路径沙箱</span>}/>
                        {loading ? <div className="loading-state"><span/>正在读取工作区…</div> : snapshot.projects.length ? <div className="project-table"><div className="project-table-head"><span>项目</span><span>授权时间</span><span>项目标识</span><span/></div>{snapshot.projects.map(project => <div className="project-table-row" key={project.id}><div className="project-name"><span className="file-icon"><Icon name="folder"/></span><div><strong>{project.name}</strong><small title={project.path}>{project.path}</small></div></div><span className="project-date">{formatDate(project.addedAt)}</span><code>{project.id}</code><button className="icon-btn danger" aria-label={`移除 ${project.name}`} onClick={() => removeProject(project)} disabled={Boolean(busy)}><Icon name="trash" size={16}/></button></div>)}</div> : <EmptyState title="从第一个项目开始" text="选择一个本地目录。文件工具会限制在目录边界内，移除授权不会删除任何文件。" action="选择项目目录" onAction={addProject}/>}
                        <div className="workspace-note"><Icon name="shield" size={15}/><span>敏感文件、路径穿越和符号链接默认被拦截。Shell 不属于文件沙箱，请根据项目信任程度选择执行模式。</span></div>
                    </section>}

                    {activeTab === 'tools' && <>
                        <div className="tools-top-grid">
                            <section className="panel strategy-panel">
                                <PanelHeader icon="zap" title="自动化边界" subtitle="切换后立即生效并持久保存"/>
                                <ModeControl mode={snapshot.automationMode} onChange={changeAutomationMode} limit={snapshot.toolCallLimit} onLimitChange={changeToolCallLimit} busy={Boolean(busy)}/>
                                <div className="security-note"><Icon name="alert" size={15}/><span>Shell 不是操作系统沙箱。处理陌生项目时建议使用需批准模式。</span></div>
                            </section>
                            <section className="panel strategy-panel">
                                <PanelHeader icon="browser" title="Gemini 窗口与后台" subtitle="自动附着本机 Chrome / Edge，关闭 WebEgg 时同步退出"/>
                                <div className="host-prefs-body">
                                    <div className="host-pref-row">
                                        <div>
                                            <strong>就绪后自动隐藏窗口</strong>
                                            <small>{snapshot.autoHideHost ? '已开启 · 登录就绪后自动隐入后台（需要登录时自动弹出）' : '已关闭 · 保持 Gemini 窗口可见'}</small>
                                        </div>
                                        <button className={`btn small ${snapshot.autoHideHost ? 'primary' : 'secondary'}`} onClick={toggleAutoHideHost} disabled={Boolean(busy)}>
                                            {snapshot.autoHideHost ? '已开启' : '点击开启'}
                                        </button>
                                    </div>
                                    <div className="host-pref-actions">
                                        <button className="btn secondary small" onClick={focusHostWindow} disabled={Boolean(busy) || hostStatus.state === 'stopped'}>呼出窗口</button>
                                        {!hostStatus.hidden && hostStatus.state !== 'stopped' && <button className="btn ghost small" onClick={hideHostWindow} disabled={Boolean(busy)}>隐藏后台</button>}
                                        <button className="btn ghost small" onClick={reconnectHost} disabled={Boolean(busy)}>重连宿主</button>
                                        <button className="btn ghost small" onClick={refreshModels} disabled={Boolean(busy) || !providerReady}>刷新模型列表</button>
                                        <button className="btn ghost small" onClick={signOutCurrentAccount} disabled={Boolean(busy) || (!providerReady && !needsLogin)}>退出登录态</button>
                                    </div>
                                </div>
                                <div className="activity-footer"><Icon name="activity" size={14}/>最近工具：{activity ? `${activity} · ${activityTime ? formatTime(activityTime) : ''}` : '暂无执行记录'}</div>
                            </section>
                        </div>

                        <section className="panel profiles-panel">
                            <PanelHeader
                                icon="user"
                                title="多账号独立浏览器管理"
                                subtitle="每个配置拥有完全隔离的 Chrome Profile 与独立 Google 登录态，互不干扰"
                                action={<div className="profile-create-inline">
                                    <input
                                        value={newProfileName}
                                        onChange={e => setNewProfileName(e.target.value)}
                                        placeholder="新账号备注名（可选）"
                                        onKeyDown={e => { if (e.key === 'Enter' && !e.nativeEvent.isComposing) createProfile(); }}
                                    />
                                    <button className="btn primary small" onClick={() => createProfile()} disabled={Boolean(busy)}><Icon name="plus" size={14}/>新建并启动</button>
                                </div>}
                            />
                            <div className="profiles-list">
                                {snapshot.profiles.map(p => {
                                    const isActive = p.id === snapshot.activeProfileId;
                                    return <div className={`profile-row ${isActive ? 'active' : ''}`} key={p.id}>
                                        <div className="profile-row-main">
                                            <strong>{p.name} {isActive && <em>当前使用</em>}</strong>
                                            <small>{p.email || '未登录或等待识别邮箱'}{p.plan ? ` · ${p.plan}` : ''}</small>
                                        </div>
                                        <div className="profile-row-actions">
                                            {!isActive && <button className="btn secondary small" onClick={() => switchProfile(p.id)} disabled={Boolean(busy)}>切换</button>}
                                            <button className="btn ghost small" onClick={() => renameProfile(p)} disabled={Boolean(busy)}>重命名</button>
                                            {p.id !== 'default' && <button className="icon-btn danger" aria-label={`删除 ${p.name}`} onClick={() => deleteProfile(p)} disabled={Boolean(busy)}><Icon name="trash" size={15}/></button>}
                                        </div>
                                    </div>;
                                })}
                            </div>
                        </section>

                        <ApprovalCenter items={snapshot.pendingApprovals} onResolve={resolveApproval} busy={Boolean(busy)}/>
                        <div className="tool-catalog">{TOOL_GROUPS.map(group => <section className={`panel tool-group ${group.tone}`} key={group.title}><div className="tool-group-title"><span><Icon name={group.icon}/></span><div><h2>{group.title}</h2><p>{group.tools.length} 项工具</p></div></div><div className="tool-list">{group.tools.map(tool => <div className="tool-item" key={tool.name}><Icon name="check" size={14}/><div><code>{tool.name}</code><span>{tool.description}</span></div></div>)}</div></section>)}</div>
                    </>}
                </div>
            </main>
        </div>

        {navOpen && <div className="nav-sheet-layer" onMouseDown={event => {if (event.target === event.currentTarget) setNavOpen(false);}}>
            <nav className="nav-sheet" aria-label="工作区导航">
                <div className="nav-sheet-head"><Brand/><button onClick={() => setNavOpen(false)} aria-label="关闭导航"><Icon name="close"/></button></div>
                <span className="nav-sheet-label">工作区</span>
                <div className="nav-sheet-links">
                    {NAV_ITEMS.map(item => <button key={item.id} className={activeTab === item.id ? 'active' : ''} onClick={() => {setActiveTab(item.id); setNavOpen(false);}}><Icon name={item.icon}/><span>{item.label}</span>{item.id === 'tools' && snapshot.pendingApprovals.length > 0 && <b>{snapshot.pendingApprovals.length}</b>}</button>)}
                </div>
                <div className="nav-sheet-foot"><span className={`mode-orb ${snapshot.automationMode}`}><Icon name={snapshot.automationMode === 'automatic' ? 'zap' : 'shield'} size={14}/></span><span>{snapshot.automationMode === 'automatic' ? '全自动执行' : '本地批准模式'}</span><ThemeToggle theme={theme} onChange={() => setTheme(theme === 'dark' ? 'light' : 'dark')}/></div>
            </nav>
        </div>}

        {confirmDialog && <div className="confirm-backdrop" onMouseDown={event => {if (event.target === event.currentTarget) setConfirmDialog(null);}}>
            <section className="confirm-modal" role="alertdialog" aria-modal="true" aria-labelledby="confirm-title" aria-describedby="confirm-message">
                <span className={`confirm-emblem ${confirmDialog.danger ? 'danger' : ''}`}><Icon name={confirmDialog.danger ? 'alert' : 'shield'} size={23}/></span>
                <h2 id="confirm-title">{confirmDialog.title}</h2>
                <p id="confirm-message">{confirmDialog.message}</p>
                <div className="confirm-actions"><button className="confirm-cancel" onClick={() => setConfirmDialog(null)}>取消</button><button className={`confirm-submit ${confirmDialog.danger ? 'danger' : ''}`} onClick={() => {const action = confirmDialog.onConfirm; setConfirmDialog(null); action();}}>{confirmDialog.confirmLabel}</button></div>
            </section>
        </div>}
    </div>;
}

function ThemeToggle({theme, onChange}: {theme: Theme; onChange: () => void}) {
    const dark = theme === 'dark';
    return <button className="theme-toggle" onClick={onChange} aria-label={dark ? '切换到日间模式' : '切换到夜间模式'} title={dark ? '切换到日间模式' : '切换到夜间模式'} aria-pressed={dark}>
        <span className="theme-track" aria-hidden="true"><i className="theme-star star-one"/><i className="theme-star star-two"/><i className="theme-star star-three"/><span className="theme-thumb"><svg className="sun-icon" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.8" strokeLinecap="round"><circle cx="12" cy="12" r="3.5"/><path d="M12 2v2M12 20v2M2 12h2M20 12h2M4.9 4.9l1.4 1.4M17.7 17.7l1.4 1.4M19.1 4.9l-1.4 1.4M6.3 17.7l-1.4 1.4"/></svg><svg className="moon-icon" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.8" strokeLinecap="round" strokeLinejoin="round"><path d="M20 15.2A8.5 8.5 0 0 1 8.8 4 8.5 8.5 0 1 0 20 15.2Z"/></svg></span></span>
    </button>;
}

function Metric({icon, label, value, detail, active = false}: {icon: IconName; label: string; value: string; detail: string; active?: boolean}) {
    return <article className="metric-card"><div className={`metric-icon ${active ? 'active' : ''}`}><Icon name={icon}/></div><div className="metric-copy"><span>{label}</span><strong title={value}>{value}</strong><small title={detail}>{detail}</small></div><i className={active ? 'active' : ''}/></article>;
}
function PanelHeader({icon, title, subtitle, action}: {icon: IconName; title: string; subtitle: string; action?: ReactNode}) {
    return <div className="panel-header"><div className="panel-title-icon"><Icon name={icon} size={17}/></div><div><h2>{title}</h2><p>{subtitle}</p></div>{action && <div className="panel-action">{action}</div>}</div>;
}
function EmptyState({title, text, action, onAction, compact = false}: {title: string; text: string; action: string; onAction: () => void; compact?: boolean}) {
    return <div className={`empty-state ${compact ? 'compact' : ''}`}><span className="empty-icon"><Icon name="folder" size={24}/></span><h3>{title}</h3><p>{text}</p><button className="btn primary" onClick={onAction}><Icon name="plus" size={16}/>{action}</button></div>;
}

function formatTime(value: string) {
    return new Date(value).toLocaleString('zh-CN', {month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit', second: '2-digit'});
}
function formatDate(value: string) {
    return new Date(value).toLocaleDateString('zh-CN', {year: 'numeric', month: '2-digit', day: '2-digit'});
}

export default App;
