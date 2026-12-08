import {useEffect, useRef, useState} from 'react';
import {host} from '../../wailsjs/go/models';
import {ChatIcon} from './ChatIcon';

export function ModelDropdown({
    currentModel,
    models,
    providerReady,
    busy,
    onSwitchModel,
    onRefreshModels,
}: {
    currentModel: string;
    models: host.ModelOption[];
    providerReady: boolean;
    busy: boolean;
    onSwitchModel: (modelName: string) => void;
    onRefreshModels: () => void;
}) {
    const [open, setOpen] = useState(false);
    const rootRef = useRef<HTMLDivElement>(null);

    useEffect(() => {
        if (!open) return;
        function onPointerDown(event: PointerEvent) {
            if (!rootRef.current?.contains(event.target as Node)) setOpen(false);
        }
        function onKeyDown(event: KeyboardEvent) {
            if (event.key === 'Escape') setOpen(false);
        }
        document.addEventListener('pointerdown', onPointerDown);
        document.addEventListener('keydown', onKeyDown);
        return () => {
            document.removeEventListener('pointerdown', onPointerDown);
            document.removeEventListener('keydown', onKeyDown);
        };
    }, [open]);

    function toggleOpen() {
        if (!providerReady) return;
        const next = !open;
        setOpen(next);
        if (next && models.length <= 1 && !busy) {
            onRefreshModels();
        }
    }

    const displayLabel = !providerReady
        ? '模型 · 等待就绪'
        : currentModel || (busy ? '同步模型中…' : '选择 Gemini 模型');

    return <div className={`model-dropdown ${open ? 'open' : ''}`} ref={rootRef}>
        <button
            type="button"
            className="model-trigger"
            onClick={toggleOpen}
            disabled={!providerReady}
            aria-haspopup="listbox"
            aria-expanded={open}
            aria-label="切换 Gemini 模型"
            title={providerReady ? '点击切换 Gemini 模型' : 'Gemini 宿主就绪后可切换模型'}
        >
            <ChatIcon name="sparkles" size={13}/>
            <span>{displayLabel}</span>
            <ChatIcon name="chevron" size={12}/>
        </button>

        {open && <div className="model-menu" role="listbox" aria-label="可用 Gemini 模型">
            <div className="model-menu-head">
                <span>GEMINI 模型</span>
                <button
                    type="button"
                    className="model-refresh-btn"
                    onClick={() => onRefreshModels()}
                    disabled={busy}
                    title="重新从 Gemini 页面同步模型列表"
                >
                    {busy ? '同步中…' : '↻ 刷新'}
                </button>
            </div>
            <div className="model-menu-items">
                {models.map(item => {
                    const isDisabled = Boolean(item.disabled);
                    const curLower = (currentModel || '').trim().toLowerCase();
                    const nameLower = item.name.toLowerCase();
                    const descLower = (item.description || '').toLowerCase();
                    const isSelected = !isDisabled && Boolean(
                        item.selected ||
                        (curLower && (nameLower === curLower || nameLower.includes(curLower) || curLower.includes(nameLower) || descLower === curLower))
                    );
                    return <button
                        key={item.name}
                        type="button"
                        role="option"
                        aria-selected={isSelected}
                        aria-disabled={isDisabled || undefined}
                        className={`model-menu-option ${isSelected ? 'selected' : ''} ${isDisabled ? 'disabled' : ''}`}
                        disabled={busy || isDisabled}
                        title={isDisabled ? (item.disabledReason || '当前模型不可用') : undefined}
                        onClick={() => {
                            if (isDisabled) return;
                            setOpen(false);
                            onSwitchModel(item.name);
                        }}
                    >
                        <div className="model-option-copy">
                            <div className="model-option-title-row">
                                <strong>{item.name}</strong>
                                {isDisabled && <em className="model-disabled-badge">{item.disabledReason || '不可用'}</em>}
                            </div>
                            {item.description && <small>{item.description}</small>}
                        </div>
                        {isSelected && <ChatIcon name="check" size={14}/>}
                    </button>;
                })}
                {models.length === 0 && <div className="model-menu-empty">
                    {busy
                        ? <><span className="tool-spinner"/><span>正在从 Gemini 窗口读取模型列表…</span></>
                        : <>
                            <span>暂未读取到模型选项</span>
                            <button type="button" onClick={() => onRefreshModels()}>点击重新获取</button>
                        </>}
                </div>}
            </div>
        </div>}
    </div>;
}

export function ThinkingDropdown({
    currentLevel,
    levels,
    providerReady,
    busy,
    onSwitchLevel,
    onRefresh,
}: {
    currentLevel: string;
    levels: host.ModelOption[];
    providerReady: boolean;
    busy: boolean;
    onSwitchLevel: (level: string) => void;
    onRefresh: () => void;
}) {
    const [open, setOpen] = useState(false);
    const rootRef = useRef<HTMLDivElement>(null);

    useEffect(() => {
        if (!open) return;
        function onPointerDown(event: PointerEvent) {
            if (!rootRef.current?.contains(event.target as Node)) setOpen(false);
        }
        function onKeyDown(event: KeyboardEvent) {
            if (event.key === 'Escape') setOpen(false);
        }
        document.addEventListener('pointerdown', onPointerDown);
        document.addEventListener('keydown', onKeyDown);
        return () => {
            document.removeEventListener('pointerdown', onPointerDown);
            document.removeEventListener('keydown', onKeyDown);
        };
    }, [open]);

    if (!providerReady || (levels.length === 0 && !currentLevel)) {
        return null;
    }

    const displayLabel = currentLevel ? `思考等级 · ${currentLevel}` : '思考等级';

    return <div className={`model-dropdown thinking-dropdown ${open ? 'open' : ''}`} ref={rootRef}>
        <button
            type="button"
            className="model-trigger thinking-trigger"
            onClick={() => {
                const next = !open;
                setOpen(next);
                if (next && levels.length <= 1 && !busy) onRefresh();
            }}
            disabled={!providerReady}
            aria-haspopup="listbox"
            aria-expanded={open}
            aria-label="切换思考程度"
            title="点击切换 Gemini 思考程度"
        >
            <ChatIcon name="brain" size={12}/>
            <span>{displayLabel}</span>
            <ChatIcon name="chevron" size={12}/>
        </button>

        {open && <div className="model-menu thinking-menu" role="listbox" aria-label="可用思考程度">
            <div className="model-menu-head">
                <span>思考程度</span>
                <button
                    type="button"
                    className="model-refresh-btn"
                    onClick={() => onRefresh()}
                    disabled={busy}
                    title="重新同步思考程度选项"
                >
                    {busy ? '同步中…' : '↻ 刷新'}
                </button>
            </div>
            <div className="model-menu-items">
                {levels.map(item => {
                    const isSelected = Boolean(
                        (currentLevel && item.name.toLowerCase() === currentLevel.toLowerCase()) ||
                        (!currentLevel && item.selected)
                    );
                    return <button
                        key={item.name}
                        type="button"
                        role="option"
                        aria-selected={isSelected}
                        className={`model-menu-option ${isSelected ? 'selected' : ''}`}
                        disabled={busy}
                        onClick={() => {
                            setOpen(false);
                            onSwitchLevel(item.name);
                        }}
                    >
                        <div className="model-option-copy">
                            <strong>{item.name}</strong>
                            {item.description && <small>{item.description}</small>}
                        </div>
                        {isSelected && <ChatIcon name="check" size={14}/>}
                    </button>;
                })}
                {levels.length === 0 && <div className="model-menu-empty">
                    {busy
                        ? <><span className="tool-spinner"/><span>正在读取思考程度选项…</span></>
                        : <>
                            <span>暂未读取到思考程度选项</span>
                            <button type="button" onClick={() => onRefresh()}>点击重新获取</button>
                        </>}
                </div>}
            </div>
        </div>}
    </div>;
}
