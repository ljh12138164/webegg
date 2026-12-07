import {chat, host} from '../../wailsjs/go/models';

export function UsageCharts({usage, hostStatus}: {usage: chat.Usage; hostStatus?: host.Status}) {
    const days = usage.days?.length ? usage.days : Array.from({length: 7}, (_, index) => chat.DayUsage.createFrom({date: dateOffset(index - 6), messages: 0, toolCalls: 0}));
    const maxValue = Math.max(1, ...days.map(day => Math.max(day.messages, day.toolCalls)));
    const categories = usage.categories?.length ? usage.categories : [];
    const maxCategory = Math.max(1, ...categories.map(item => item.count));
    const models = usage.models?.length ? usage.models : [];
    const maxModelTokens = Math.max(1, ...models.map(item => item.estimatedTokens));
    const accounts = usage.accounts?.length ? usage.accounts : [];
    const width = 620;
    const height = 170;
    const chartBottom = 136;
    const chartTop = 18;
    const slot = width / days.length;
    const barWidth = Math.min(18, slot * 0.24);

    return <section className="usage-section">
        <div className="usage-summary">
            <div>
                <h2>活动趋势与模型消耗</h2>
                <p>
                    统计本机保留的对话、消息与工具调用历史
                    {hostStatus?.accountEmail ? ` · 账号 ${hostStatus.accountEmail}` : ''}
                    {hostStatus?.currentModel ? ` · 当前模型 ${hostStatus.currentModel}` : ''}
                </p>
            </div>
            <div className="usage-kpis">
                <div><span>会话</span><strong>{usage.conversations}</strong></div>
                <div><span>消息</span><strong>{usage.messages}</strong></div>
                <div><span>工具调用</span><strong>{usage.toolCalls}</strong></div>
                <div><span>估算 Tokens</span><strong>{formatCompact(usage.estimatedTokens || 0)}</strong></div>
                <div><span>归档</span><strong>{usage.archivedCount}</strong></div>
            </div>
        </div>
        <div className="usage-grid">
            <article className="usage-chart-card">
                <div className="usage-chart-head"><div><h3>最近 7 天活动</h3><p>消息与工具调用趋势</p></div><div className="chart-legend"><span className="messages">消息</span><span className="tools">工具调用</span></div></div>
                <svg className="activity-chart" viewBox={`0 0 ${width} ${height}`} role="img" aria-label="最近七天消息和工具调用柱状图">
                    {[0, 0.25, 0.5, 0.75, 1].map(ratio => <line key={ratio} x1="0" x2={width} y1={chartTop + (chartBottom - chartTop) * ratio} y2={chartTop + (chartBottom - chartTop) * ratio} className="chart-gridline"/>)}
                    {days.map((day, index) => {
                        const center = slot * index + slot / 2;
                        const messageHeight = (day.messages / maxValue) * (chartBottom - chartTop);
                        const toolHeight = (day.toolCalls / maxValue) * (chartBottom - chartTop);
                        return <g key={day.date}>
                            <rect className="bar-message" x={center - barWidth - 2} y={chartBottom - messageHeight} width={barWidth} height={messageHeight} rx="3"/>
                            <rect className="bar-tool" x={center + 2} y={chartBottom - toolHeight} width={barWidth} height={toolHeight} rx="3"/>
                            <text className="chart-label" x={center} y={chartBottom + 19} textAnchor="middle">{formatDay(day.date)}</text>
                            {(day.messages > 0 || day.toolCalls > 0) && <text className="chart-value" x={center} y={Math.min(chartBottom - Math.max(messageHeight, toolHeight) - 6, chartBottom - 6)} textAnchor="middle">{Math.max(day.messages, day.toolCalls)}</text>}
                        </g>;
                    })}
                </svg>
            </article>
            <article className="usage-chart-card distribution-card">
                <div className="usage-chart-head"><div><h3>工具能力分布</h3><p>已调用 {usage.tools?.length || 0} 种工具</p></div></div>
                {categories.length ? <div className="distribution-list">{categories.map((item, index) => <div className="distribution-row" key={item.name}><div><span>{item.name}</span><b>{item.count}</b></div><div className="distribution-track"><i style={{width: `${Math.max(6, (item.count / maxCategory) * 100)}%`, opacity: 1 - index * 0.12}}/></div></div>)}</div> : <div className="chart-empty"><span/><strong>还没有工具调用数据</strong><p>开始一次项目任务后，这里会显示真实能力分布。</p></div>}
                <div className="category-legend">{categories.slice(0, 6).map(item => <span key={item.name}>{item.name} <b>{item.count}</b></span>)}</div>
            </article>
        </div>
        <div className="model-usage-panel">
            <div className="usage-chart-head">
                <div><h3>按模型用量明细</h3><p>统计本机记录的各模型消息量、工具调用、输入/输出字符及估算 Token（输入 {formatCompact(usage.promptChars || 0)} 字 / 输出 {formatCompact(usage.responseChars || 0)} 字）</p></div>
                {usage.errorCount > 0 && <span className="model-error-pill">失败 {usage.errorCount} 次</span>}
            </div>
            {models.length ? <div className="model-usage-list">
                {models.map(item => <div className="model-usage-row" key={item.model}>
                    <div className="model-usage-main">
                        <strong>{item.model}</strong>
                        <span>{item.messages} 消息 · {item.toolCalls} 工具 · 输入 {formatCompact(item.promptChars || 0)} / 输出 {formatCompact(item.responseChars || 0)} 字 · ~{formatCompact(item.estimatedTokens)} tokens{item.errors > 0 ? ` · ${item.errors} 失败` : ''}</span>
                    </div>
                    <div className="distribution-track"><i style={{width: `${Math.max(6, (item.estimatedTokens / maxModelTokens) * 100)}%`}}/></div>
                </div>)}
            </div> : <div className="model-usage-empty">暂无模型用量记录，发送一条任务后将自动统计当前模型消耗。</div>}
        </div>
        <div className="model-usage-panel">
            <div className="usage-chart-head">
                <div><h3>按账号滚动窗口统计</h3><p>统计每个 Google 账号最近 3 小时 / 24 小时 / 7 天的真实发送与工具消耗，便于监控限额节奏</p></div>
            </div>
            {accounts.length ? <div className="account-usage-grid">
                {accounts.map(acc => <div className="account-usage-card" key={acc.accountEmail}>
                    <div className="account-usage-head">
                        <strong>{acc.accountEmail}</strong>
                        {acc.errors24h > 0 && <span className="model-error-pill">24h 失败 {acc.errors24h}</span>}
                    </div>
                    <div className="account-usage-windows">
                        <div><span>近 3 小时</span><b>{acc.messages3h} 消息</b></div>
                        <div><span>24 小时</span><b>{acc.messages24h} 消息 · ~{formatCompact(acc.tokens24h)} tok</b></div>
                        <div><span>近 7 天</span><b>{acc.messages7d} 消息</b></div>
                        <div><span>24h 工具</span><b>{acc.toolCalls24h} 次</b></div>
                    </div>
                </div>)}
            </div> : <div className="model-usage-empty">暂无按账号分段统计记录，发消息后将自动按当前登录邮箱归档。</div>}
        </div>
    </section>;
}

function formatDay(date: string) {
    const value = new Date(`${date}T00:00:00`);
    return `${value.getMonth() + 1}/${value.getDate()}`;
}
function dateOffset(offset: number) {
    const date = new Date();
    date.setDate(date.getDate() + offset);
    return date.toISOString().slice(0, 10);
}
function formatCompact(value: number) {
    if (value >= 1_000_000) return `${(value / 1_000_000).toFixed(1)}M`;
    if (value >= 1_000) return `${(value / 1_000).toFixed(1)}K`;
    return String(value);
}
