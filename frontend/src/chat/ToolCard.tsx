import {useState} from 'react';
import {chat} from '../../wailsjs/go/models';
import {ChatIcon, ChatIconName} from './ChatIcon';

interface ToolResultEnvelope {
    ok?: boolean;
    error?: {code?: string; message?: string};
    result?: unknown;
}

interface DirectoryEntry {
    path?: string;
    name?: string;
    type?: string;
    size?: number;
}

interface ProjectEntry {
    id: string;
    name: string;
}

interface ProcessInfo {
    exitCode?: number;
    durationMs?: number;
    timedOut?: boolean;
    stdout?: string;
    stderr?: string;
}

interface MatchItem {
    path?: string;
    line?: number;
    text?: string;
}

interface CommitItem {
    hash: string;
    shortHash: string;
    subject: string;
    author?: string;
}

interface ToolDataShape {
    content?: string;
    path?: string;
    totalLines?: number;
    hash?: string;
    entries?: DirectoryEntry[];
    projects?: ProjectEntry[];
    process?: ProcessInfo;
    diff?: string;
    status?: string;
    matches?: Array<string | MatchItem>;
    commits?: CommitItem[];
}

function asRecord(value: unknown): Record<string, unknown> | null {
    if (typeof value === 'object' && value !== null && !Array.isArray(value)) {
        return value as Record<string, unknown>;
    }
    return null;
}

function asToolEnvelope(value: unknown): ToolResultEnvelope {
    const rec = asRecord(value);
    if (!rec) return {};
    const errRec = asRecord(rec.error);
    return {
        ok: typeof rec.ok === 'boolean' ? rec.ok : undefined,
        error: errRec ? {
            code: typeof errRec.code === 'string' ? errRec.code : undefined,
            message: typeof errRec.message === 'string' ? errRec.message : undefined,
        } : undefined,
        result: rec.result,
    };
}

export function ToolCard({message, renderMode}: {message: chat.Message; renderMode: boolean}) {
    const [expanded, setExpanded] = useState(false);
    const [tab, setTab] = useState<'result' | 'arguments'>('result');
    const running = message.status === 'running';
    const envelope = asToolEnvelope(message.result);
    const failed = !running && envelope.ok === false;
    const tool = message.tool || '';
    const args = asRecord(message.arguments) || {};
    const summary = toolSummary(tool, args);
    const icon = toolIcon(tool);

    return <article className={`local-tool-card ${running ? 'running' : failed ? 'failed' : 'complete'}`}>
        <button className="local-tool-head" onClick={() => setExpanded(!expanded)} aria-expanded={expanded}>
            <span className="local-tool-icon">{running ? <span className="tool-spinner"/> : <ChatIcon name={icon} size={15}/>}</span>
            <span className="local-tool-name">{tool.replace('webegg_', '')}</span>
            <span className="local-tool-summary" title={summary}>{summary}</span>
            <span className="local-tool-status">{running ? '执行中' : failed ? '失败' : '已完成'}</span>
            <ChatIcon name="chevron" size={13}/>
        </button>
        {expanded && <div className="local-tool-body">
            <div className="tool-tabs" role="tablist">
                <button className={tab === 'result' ? 'active' : ''} onClick={() => setTab('result')} role="tab" aria-selected={tab === 'result'}>执行结果</button>
                <button className={tab === 'arguments' ? 'active' : ''} onClick={() => setTab('arguments')} role="tab" aria-selected={tab === 'arguments'}>调用参数</button>
                <span>WEBEGG · LOCAL MCP</span>
            </div>
            {tab === 'arguments' ? <pre className="tool-json">{formatJSON(message.arguments)}</pre> : running ? <div className="tool-waiting"><span className="tool-spinner"/>正在等待本地执行结果…</div> : <ToolResult value={message.result} renderMode={renderMode}/>}
        </div>}
    </article>;
}

function ToolResult({value, renderMode}: {value: unknown; renderMode: boolean}) {
    if (!renderMode) return <pre className="tool-json">{formatJSON(value)}</pre>;
    const envelope = asToolEnvelope(value);
    const rawData = envelope.result ?? value;
    const data = (asRecord(rawData) || {}) as ToolDataShape;
    if (envelope.ok === false) return <div className="tool-error"><ChatIcon name="alert" size={16}/><div><strong>{envelope.error?.code || 'TOOL_ERROR'}</strong><p>{envelope.error?.message || '工具执行失败'}</p></div></div>;
    if (typeof data.content === 'string') return <div className="file-result"><div className="result-meta"><span>{data.path || '文件内容'}</span>{data.totalLines !== undefined && <span>{data.totalLines} 行</span>}{data.hash && <span>SHA {String(data.hash).slice(0, 10)}</span>}</div><pre className="file-content">{data.content || '（空文件）'}</pre></div>;
    if (Array.isArray(data.entries)) return <div className="directory-result"><div className="result-meta"><span>{data.path || '项目根目录'}</span><span>{data.entries.length} 项</span></div><div className="directory-table">{data.entries.map((entry, index) => <div className="directory-row" key={`${entry.path ?? entry.name ?? 'entry'}-${index}`}><ChatIcon name={entry.type === 'directory' ? 'folder' : 'file'} size={14}/><span>{entry.name}</span><small>{entry.type === 'directory' ? '目录' : formatBytes(entry.size)}</small></div>)}</div></div>;
    if (Array.isArray(data.projects)) return <div className="project-result">{data.projects.map(project => <div key={project.id}><ChatIcon name="folder" size={15}/><span><strong>{project.name}</strong><code>{project.id}</code></span></div>)}</div>;
    if (data.process) return <div className="process-result"><div className="result-meta"><span>退出码 {data.process.exitCode}</span><span>{data.process.durationMs} ms</span>{data.process.timedOut && <span>已超时</span>}</div>{data.process.stdout && <pre className="terminal-output">{data.process.stdout}</pre>}{data.process.stderr && <pre className="terminal-output stderr">{data.process.stderr}</pre>}{!data.process.stdout && !data.process.stderr && <div className="muted-result">命令完成，没有标准输出。</div>}</div>;
    if (typeof data.diff === 'string') return <pre className="diff-output">{data.diff || '没有差异'}</pre>;
    if (typeof data.status === 'string') return <pre className="terminal-output">{data.status}</pre>;
    if (Array.isArray(data.matches)) return <div className="matches-result">{data.matches.map((match, index) => !match ? null : typeof match === 'string' ? <code key={index}>{match}</code> : <div className="match-row" key={index}><span>{match.path}:{match.line}</span><code>{match.text}</code></div>)}</div>;
    if (Array.isArray(data.commits)) return <div className="commit-result">{data.commits.map(commit => <div key={commit.hash}><code>{commit.shortHash}</code><span>{commit.subject}</span><small>{commit.author}</small></div>)}</div>;
    return <pre className="tool-json">{formatJSON(rawData)}</pre>;
}

function asString(value: unknown): string {
    return typeof value === 'string' ? value : '';
}

function asNumber(value: unknown): number | undefined {
    return typeof value === 'number' ? value : undefined;
}

function toolSummary(tool: string, args: Record<string, unknown>): string {
    if (tool === 'webegg_project_list') return '授权项目';
    if (tool === 'webegg_directory_list') return asString(args.path) || '项目根目录';
    if (tool === 'webegg_glob' || tool === 'webegg_grep') return asString(args.pattern);
    if (tool === 'webegg_shell_run') return asString(args.command);
    if (tool === 'webegg_shell_start') return asString(args.command);
    if (tool === 'webegg_process_list') return '后台进程状态';
    if (tool === 'webegg_process_logs' || tool === 'webegg_process_stop') return asString(args.processId);
    if (tool === 'webegg_project_script') return asString(args.script);
    if (tool === 'webegg_git_status') return '工作区状态';
    if (tool === 'webegg_git_diff') return asString(args.path) || (args.staged === true ? '暂存区差异' : '工作区差异');
    if (tool === 'webegg_git_log') return `${asNumber(args.limit) ?? 20} 条提交`;
    return asString(args.path) || '本地项目';
}
function toolIcon(tool: string): ChatIconName {
    if (tool.includes('shell') || tool.includes('script')) return 'terminal';
    if (tool.includes('grep') || tool.includes('glob')) return 'search';
    if (tool.includes('directory') || tool.includes('project')) return 'folder';
    if (tool.includes('file')) return 'file';
    return 'tool';
}
function formatJSON(value: unknown) { return value === undefined ? '无返回内容' : typeof value === 'string' ? value : JSON.stringify(value, null, 2); }
function formatBytes(value: number | undefined) { if (value === undefined) return ''; if (value < 1024) return `${value} B`; if (value < 1024 * 1024) return `${(value / 1024).toFixed(1)} KB`; return `${(value / 1024 / 1024).toFixed(1)} MB`; }
