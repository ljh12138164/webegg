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
        if (next && models.length === 0 && !busy) {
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
                    const isSelected = Boolean(
                        (currentModel && item.name.toLowerCase() === currentModel.toLowerCase()) ||
                        (!currentModel && item.selected)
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
                            onSwitchModel(item.name);
                        }}
                    >
                        <div className="model-option-copy">
                            <strong>{item.name}</strong>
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
