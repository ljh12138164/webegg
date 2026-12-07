(() => {
  if (globalThis.__webeggBridge && typeof globalThis.__webeggBridge.destroy === 'function') {
    globalThis.__webeggBridge.destroy();
  }

  function emit(payload) {
    if (typeof globalThis.__webeggEmit === 'function') {
      try {
        globalThis.__webeggEmit(JSON.stringify(payload));
      } catch {
        // Ignore binding transport errors when page is unloading.
      }
    }
  }

  function isElementVisible(el) {
    if (!el) return false;
    try {
      const style = getComputedStyle(el);
      if (style.display === 'none' || style.visibility === 'hidden' || style.opacity === '0') {
        return false;
      }
      const rect = el.getBoundingClientRect();
      return rect.width > 0 && rect.height > 0;
    } catch {
      return true;
    }
  }

  // Strictly match visible elements unless allowHidden=true.
  function firstVisibleMatch(doc, selectors, allowHidden = false) {
    for (const selector of selectors) {
      let nodes;
      try {
        nodes = doc.querySelectorAll(selector);
      } catch {
        continue;
      }
      for (const el of nodes) {
        if (isElementVisible(el)) return el;
      }
    }
    if (allowHidden) {
      for (const selector of selectors) {
        try {
          const el = doc.querySelector(selector);
          if (el) return el;
        } catch {
          // Ignore unsupported selector syntax.
        }
      }
    }
    return null;
  }

  function findInput(doc = document) {
    return firstVisibleMatch(doc, [
      'rich-textarea div.ql-editor[contenteditable="true"]',
      'div.ql-editor[contenteditable="true"]',
      'div[contenteditable="true"][role="textbox"]',
      'textarea[aria-label*="prompt" i]',
      'textarea[placeholder*="prompt" i]',
      'textarea',
    ]);
  }

  function findSendButton(doc = document) {
    const selectors = [
      'button[data-testid="send-button"]',
      'button.send-button:not(.stop)',
      'button[aria-label*="Send message" i]',
      'button[aria-label="Send" i]',
      'button[aria-label*="发送" i]',
      'button:has(mat-icon[data-mat-icon-name="send"])',
      'button:has(mat-icon[fonticon="send"])',
      'ms-run-button button',
    ];
    for (const selector of selectors) {
      let nodes;
      try {
        nodes = doc.querySelectorAll(selector);
      } catch {
        continue;
      }
      for (const el of nodes) {
        const label = (el.getAttribute('aria-label') || '').toLowerCase();
        if (el.classList.contains('stop') || label.includes('stop') || label.includes('停止')) {
          continue;
        }
        if (isElementVisible(el)) return el;
      }
    }
    return null;
  }

  function findStopButton(doc = document) {
    return firstVisibleMatch(doc, [
      'button.send-button.stop',
      'button.stop',
      'button[aria-label*="Stop response" i]',
      'button[aria-label*="Stop generating" i]',
      'button[aria-label*="停止生成" i]',
      'button[aria-label*="停止" i]',
      'button:has(mat-icon[data-mat-icon-name="stop"])',
      'button:has(mat-icon[fonticon="stop"])',
    ], false);
  }

  function isGenerating(doc = document) {
    return Boolean(findStopButton(doc));
  }

  function isSendButtonReady(button) {
    return Boolean(
      button &&
      isElementVisible(button) &&
      !button.disabled &&
      button.getAttribute('aria-disabled') !== 'true' &&
      button.getAttribute('data-disabled') !== 'true'
    );
  }

  function readInputValue(input) {
    if (!input) return '';
    if ('value' in input && typeof input.value === 'string') return input.value;
    return String(input.innerText || input.textContent || '');
  }

  function setInputFallback(input, value) {
    if (!input) return false;
    input.focus();
    if (input.isContentEditable) {
      const view = input.ownerDocument.defaultView;
      const selection = view.getSelection();
      const range = input.ownerDocument.createRange();
      range.selectNodeContents(input);
      selection.removeAllRanges();
      selection.addRange(range);

      let inserted = false;
      try {
        inserted = input.ownerDocument.execCommand('insertText', false, value);
      } catch {
        inserted = false;
      }

      if (!inserted || readInputValue(input).trim() === '') {
        try {
          const transfer = new DataTransfer();
          transfer.setData('text/plain', value);
          input.dispatchEvent(new ClipboardEvent('paste', {
            clipboardData: transfer,
            bubbles: true,
            cancelable: true,
          }));
        } catch {
          // Fallback below updates textContent directly.
        }
      }

      if (readInputValue(input).trim() === '') {
        input.textContent = value;
        input.dispatchEvent(new InputEvent('input', {
          bubbles: true,
          inputType: 'insertText',
          data: value,
        }));
      }
    } else {
      const view = input.ownerDocument.defaultView;
      const isTextarea = input.tagName.toLowerCase() === 'textarea';
      const prototype = isTextarea ? view.HTMLTextAreaElement.prototype : view.HTMLInputElement.prototype;
      const setter = Object.getOwnPropertyDescriptor(prototype, 'value')?.set;
      if (input._valueTracker) input._valueTracker.setValue('');
      if (setter) setter.call(input, value);
      else input.value = value;
      input.dispatchEvent(new Event('input', { bubbles: true }));
      input.dispatchEvent(new Event('change', { bubbles: true }));
    }
    return readInputValue(input).trim().length > 0;
  }

  function findLatestReply(doc = document) {
    const selectors = [
      'model-response',
      "[data-test-id='model-response']",
      "ms-chat-turn[data-turn-role='Model']",
      'message-content',
      '.model-response-text',
    ];
    for (const selector of selectors) {
      const replies = doc.querySelectorAll(selector);
      if (replies.length) return replies[replies.length - 1];
    }
    return null;
  }

  function clearInput(input) {
    if (!input) return;
    input.focus();
    if (input.isContentEditable) {
      const view = input.ownerDocument.defaultView;
      const selection = view.getSelection();
      const range = input.ownerDocument.createRange();
      range.selectNodeContents(input);
      selection.removeAllRanges();
      selection.addRange(range);
      try {
        input.ownerDocument.execCommand('delete', false, null);
      } catch {
        // Fallback below clears textContent directly.
      }
      if (readInputValue(input).trim() !== '') {
        input.textContent = '';
        input.dispatchEvent(new InputEvent('input', { bubbles: true, inputType: 'deleteContentBackward' }));
      }
    } else {
      const view = input.ownerDocument.defaultView;
      const isTextarea = input.tagName.toLowerCase() === 'textarea';
      const prototype = isTextarea ? view.HTMLTextAreaElement.prototype : view.HTMLInputElement.prototype;
      const setter = Object.getOwnPropertyDescriptor(prototype, 'value')?.set;
      if (input._valueTracker) input._valueTracker.setValue('');
      if (setter) setter.call(input, '');
      else input.value = '';
      input.dispatchEvent(new Event('input', { bubbles: true }));
      input.dispatchEvent(new Event('change', { bubbles: true }));
    }
  }

  function extractThoughtText(reply) {
    if (!reply) return '';
    const scope = (typeof reply.closest === 'function'
      ? reply.closest('conversation-container, .conversation-container, .response-container, ms-chat-turn')
      : null) || reply;
    const nodes = scope.querySelectorAll(
      "model-thoughts, .model-thoughts, [data-test-id='model-thoughts'], .thoughts-content"
    );
    if (!nodes.length) return '';
    const parts = [];
    for (const node of nodes) {
      const clone = node.cloneNode(true);
      clone.querySelectorAll('button, mat-icon, .mat-icon, .thoughts-header').forEach((n) => n.remove());
      const raw = serializeReplyNode(clone).replace(/[ \t]+\n/g, '\n').replace(/\n{3,}/g, '\n\n').trim();
      const cleaned = raw.replace(/^(show thinking|hide thinking|显示思路|隐藏思路)\s*/i, '').trim();
      if (cleaned && !parts.some((p) => p === cleaned || p.includes(cleaned))) parts.push(cleaned);
    }
    return parts.join('\n\n').trim();
  }

  function extractInteractiveOptions(reply, doc = document) {
    if (!reply) return { options: [], elements: [] };
    const turnContainer = (typeof reply.closest === 'function'
      ? reply.closest('conversation-container, .conversation-container, .response-container, ms-chat-turn')
      : null) || reply;

    const containers = [];
    const seenContainers = new Set();
    const addContainer = (el) => {
      if (el && !seenContainers.has(el)) {
        seenContainers.add(el);
        containers.push(el);
      }
    };

    const suggestionSelectors = [
      'suggested-prompts',
      '.suggested-prompts',
      '.suggestion-chips',
      '.follow-up-prompts',
      '.prompt-suggestions',
      '.mat-mdc-chip-set',
      "[data-test-id*='suggestion']",
      "[data-test-id*='choice']",
      "[role='radiogroup']",
    ];
    for (const sel of suggestionSelectors) {
      try {
        turnContainer.querySelectorAll(sel).forEach(addContainer);
        if (turnContainer !== reply && turnContainer.parentElement) {
          // Only pick trailing global suggestion containers when this reply is the latest reply.
          if (reply === findLatestReply(doc)) {
            doc.querySelectorAll(sel).forEach((el) => {
              if (!el.closest('conversation-container, .conversation-container, ms-chat-turn') || turnContainer.contains(el)) {
                addContainer(el);
              }
            });
          }
        }
      } catch {}
    }

    const excludedRe = /^(copy|复制|like|dislike|good|bad|share|分享|more|更多|redo|regenerate|重新生成|listen|朗读|export|导出|edit|编辑|赞|踩|反馈|feedback|flag|report|pin|download|下载|expand|展开|collapse|收起|show drafts|查看草稿|modify|修改回复|show thinking|hide thinking|显示思路|隐藏思路|open in|在.*中打开)/i;
    const elements = [];
    const options = [];
    const seenLabels = new Set();

    const collectFrom = (root) => {
      let candidates = [];
      try {
        candidates = Array.from(root.querySelectorAll("button, [role='button'], [role='option'], [role='radio'], mat-chip-option, .mat-mdc-chip"));
      } catch {
        return;
      }
      for (const el of candidates) {
        if (!isElementVisible(el)) continue;
        if (el.closest('message-actions, response-actions, model-thoughts, .model-thoughts, pre, code-block')) continue;
        const aria = (el.getAttribute('aria-label') || '').trim();
        const rawText = readElementLabelText(el);
        const text = rawText || aria;
        if (!text || text.length < 2 || text.length > 240) continue;
        if (excludedRe.test(text) || excludedRe.test(aria)) continue;
        const lines = String((el.innerText || el.textContent || '')).split(/\r?\n/).map((s) => normalizeModelLabel(s)).filter(Boolean);
        const label = normalizeModelLabel(lines[0] || text);
        const description = lines.length > 1 ? lines.slice(1).join(' ').trim() : '';
        if (!label || seenLabels.has(label.toLowerCase())) continue;
        seenLabels.add(label.toLowerCase());
        elements.push(el);
        options.push({ label, description });
        if (options.length >= 6) return;
      }
    };

    for (const c of containers) {
      collectFrom(c);
      if (options.length >= 6) break;
    }

    return { options, elements };
  }

  function extractReplyText(reply) {
    if (!reply) return '';
    // Prefer inner message-content so thinking containers outside it are naturally excluded.
    const target = reply.querySelector('message-content, .model-response-text') || reply;
    const clone = target.cloneNode(true);
    clone.querySelectorAll(
      "model-thoughts, .model-thoughts, [data-test-id='model-thoughts'], .thoughts-header, .thoughts-content, .code-block-decoration, message-actions, response-actions, suggested-prompts, .suggested-prompts, .suggestion-chips, .follow-up-prompts, .prompt-suggestions, .mat-mdc-chip-set, [data-test-id*='suggestion'], [data-test-id*='choice'], [role='radiogroup'], button, mat-icon, .mat-icon"
    ).forEach((node) => node.remove());

    clone.querySelectorAll('pre').forEach((block) => {
      const code = block.querySelector('code') || block;
      const raw = String(code.textContent || '').trim();
      const lang = `${block.className || ''} ${code.className || ''}`.toLowerCase();
      if (!raw) return;
      if (/^```/.test(raw)) {
        block.textContent = `\n${raw}\n`;
        return;
      }
      if (/webegg/.test(lang) || (raw.includes('"tool"') && raw.includes('webegg_'))) {
        block.textContent = `\n\`\`\`webegg\n${raw}\n\`\`\`\n`;
      } else {
        block.textContent = `\n\`\`\`\n${raw}\n\`\`\`\n`;
      }
    });

    // Preserve block structure as clean Markdown instead of mashing nodes with flat textContent.
    let extracted = serializeReplyNode(clone)
      .replace(/[ \t]+\n/g, '\n')
      .replace(/\n{3,}/g, '\n\n')
      .trim();

    if (!extracted) {
      // Fallback: inspect raw pre blocks directly so tool JSON is never lost.
      const pres = Array.from(reply.querySelectorAll('pre'));
      const parts = pres.map((block) => {
        const code = block.querySelector('code') || block;
        const raw = String(code.textContent || '').trim();
        if (!raw) return '';
        if (raw.includes('"tool"') && raw.includes('webegg_')) {
          return `\`\`\`webegg\n${raw}\n\`\`\``;
        }
        return raw;
      }).filter(Boolean);
      extracted = parts.join('\n').trim();
    }
    return extracted;
  }

  function serializeReplyNode(node) {
    if (!node) return '';
    if (node.nodeType === 3) {
      return String(node.nodeValue || '').replace(/\u00a0/g, ' ');
    }
    if (node.nodeType !== 1) return '';
    const tag = node.tagName.toLowerCase();
    if (tag === 'pre') {
      return `\n${String(node.textContent || '').trim()}\n\n`;
    }
    if (tag === 'br') return '\n';
    if (tag === 'hr') return '\n---\n\n';
    if (tag === 'code') {
      const text = String(node.textContent || '');
      if (!text.includes('\n')) return `\`${text}\``;
      return text;
    }

    const inner = Array.from(node.childNodes).map(serializeReplyNode).join('');
    if (!inner.trim()) return '';
    if (/^h([1-6])$/.test(tag)) {
      const level = '#'.repeat(Number(tag.slice(1)));
      return `\n${level} ${inner.trim()}\n\n`;
    }
    if (tag === 'li') {
      return `\n- ${inner.trim().replace(/\n+/g, '\n  ')}`;
    }
    if (tag === 'ul' || tag === 'ol') {
      return `\n${inner.replace(/^\n+/, '')}\n\n`;
    }
    if (tag === 'blockquote') {
      const lines = inner.trim().split('\n').map((line) => `> ${line}`).join('\n');
      return `\n${lines}\n\n`;
    }
    if (tag === 'tr') {
      const cells = Array.from(node.children).map((cell) => serializeReplyNode(cell).trim().replace(/\s+/g, ' '));
      return `\n| ${cells.join(' | ')} |`;
    }
    if (tag === 'table') {
      return `\n${inner.trim()}\n\n`;
    }
    if (tag === 'p') {
      return `${inner.trim()}\n\n`;
    }
    return inner;
  }

  function detectAccountInfo(doc = document) {
    const selectors = [
      'a[aria-label*="Google 账号" i]',
      'a[aria-label*="Google Account" i]',
      'button[aria-label*="Google 账号" i]',
      'button[aria-label*="Google Account" i]',
      'a[href*="SignOutOptions"]',
      '[data-ogsr-up]',
    ];
    for (const selector of selectors) {
      const el = doc.querySelector(selector);
      if (!el) continue;
      const label = `${el.getAttribute('aria-label') || ''} ${el.getAttribute('title') || ''} ${el.textContent || ''}`.trim();
      const emailMatch = label.match(/[a-zA-Z0-9._%+-]+@[a-zA-Z0-9.-]+\.[a-zA-Z]{2,}/);
      if (emailMatch) {
        return { email: emailMatch[0], label };
      }
      if (label) {
        return { email: '', label };
      }
    }
    return { email: '', label: '' };
  }

  function stripNonLabelNodes(root) {
    if (!root) return null;
    const clone = root.cloneNode(true);
    clone.querySelectorAll(
      'mat-icon, .mat-icon, svg, .mat-mdc-button-ripple, .mat-mdc-button-persistent-ripple, .mat-mdc-focus-indicator, .mat-mdc-button-touch-target'
    ).forEach((node) => node.remove());
    return clone;
  }

  function normalizeModelLabel(raw) {
    return String(raw || '')
      .replace(/\b(keyboard_arrow_down|arrow_drop_down|expand_more|expand_less|check_circle|radio_button_checked)\b/gi, '')
      .replace(/\s+/g, ' ')
      .trim();
  }

  function readElementLabelText(el) {
    if (!el) return '';
    const clone = stripNonLabelNodes(el);
    return normalizeModelLabel(clone ? (clone.innerText || clone.textContent) : (el.innerText || el.textContent));
  }

  function findModelPickerButton(doc = document) {
    const explicit = firstVisibleMatch(doc, [
      'bard-mode-switcher button',
      'bard-mode-switcher [role="button"]',
      'model-picker button',
      'model-picker [role="button"]',
      'button[data-test-id="bard-mode-menu-button"]',
      '[data-test-id="bard-mode-menu-button"] button',
      'button[data-testid="model-switcher-button"]',
      'button.input-area-switch',
      'button.logo-pill-btn',
      '.input-area button[aria-haspopup="menu"]',
      '.input-area button[aria-haspopup="listbox"]',
      'input-container button[aria-haspopup="menu"]',
      'input-container button[aria-haspopup="listbox"]',
      'button[aria-label*="model" i]',
      'button[aria-label*="模型" i]',
    ]);
    if (explicit) return explicit;

    // Heuristic fallback: visible trigger matching known Gemini model/mode labels.
    const candidates = Array.from(doc.querySelectorAll('button, [role="button"]'));
    for (const btn of candidates) {
      if (!isElementVisible(btn)) continue;
      const txt = readElementLabelText(btn);
      if (!txt || txt.length > 48) continue;
      const label = (btn.getAttribute('aria-label') || '').toLowerCase();
      if (/send|发送|stop|停止|mic|麦克风|语音|upload|上传|tools|工具|canvas|画布|new chat|新对话/.test(label)) {
        continue;
      }
      if (/^(工具|canvas|画布|deep research|深度研究|\+)$/i.test(txt)) {
        continue;
      }
      if (/\b(flash|pro|thinking|deep|reasoning|neon|ultra|plus|fast|2\.5|2\.0|3\.|4\.)\b|快速|思考|高|进阶|推理/i.test(txt) &&
          (btn.getAttribute('aria-haspopup') || btn.closest('.input-area, input-container, bard-mode-switcher, header') || btn.querySelector('mat-icon, svg'))) {
        return btn;
      }
    }
    return null;
  }

  function isOverlayItemRenderable(el) {
    if (!el) return false;
    try {
      const style = getComputedStyle(el);
      if (style.display === 'none' || style.visibility === 'hidden') return false;
      const rect = el.getBoundingClientRect();
      return rect.width > 0 && rect.height > 0;
    } catch {
      return true;
    }
  }

  function queryModelMenuNodes(doc = document, picker = null) {
    const selectors = [
      '.cdk-overlay-container [role="menuitem"]',
      '.cdk-overlay-container [role="menuitemradio"]',
      '.cdk-overlay-container [role="menuitemcheckbox"]',
      '.cdk-overlay-container [role="option"]',
      '.cdk-overlay-container button.mat-mdc-menu-item',
      '.cdk-overlay-container .bard-mode-list-button',
      '.cdk-overlay-container .cdk-overlay-pane button',
      'bard-mode-switcher [role="menuitem"]',
      'bard-mode-switcher [role="option"]',
      '[role="menu"] [role="menuitem"]',
      '[role="listbox"] [role="option"]',
    ];
    const results = [];
    const seenEl = new Set();
    for (const selector of selectors) {
      let nodes;
      try {
        nodes = doc.querySelectorAll(selector);
      } catch {
        continue;
      }
      for (const node of nodes) {
        if (seenEl.has(node)) continue;
        if (picker && (node === picker || picker.contains(node))) continue;
        if (!isOverlayItemRenderable(node)) continue;
        seenEl.add(node);
        results.push(node);
      }
    }
    return results;
  }

  function parseModelMenuItem(item, activeLabel = '') {
    const tag = (item.tagName || '').toLowerCase();
    if (tag === 'a' && item.getAttribute('href')) {
      return null;
    }
    const clone = stripNonLabelNodes(item);
    const rawLines = String((clone ? (clone.innerText || clone.textContent) : (item.innerText || item.textContent)) || '')
      .split(/\r?\n/)
      .map((line) => normalizeModelLabel(line))
      .filter(Boolean);
    if (!rawLines.length) return null;

    const fullText = rawLines.join(' ');
    if (/^(升级|upgrade|google ai|learn more|了解更多|管理|manage)/i.test(fullText) && rawLines.length <= 2) {
      return null;
    }

    const explicitTitleEl = item.querySelector(
      '.mode-title, .gds-label-l, [data-test-id*="title"], [class*="mode-title"], [class*="model-name"]'
    );
    let name = '';
    if (explicitTitleEl) {
      name = readElementLabelText(explicitTitleEl);
    }
    let descStart = 1;
    if (!name) {
      const firstIsBadge = rawLines.length > 1 && /^(new|新|beta|preview|pro)$/i.test(rawLines[0]);
      if (firstIsBadge) {
        name = rawLines[1];
        descStart = 2;
      } else {
        name = rawLines[0];
        descStart = 1;
      }
    } else if (rawLines[0] === name) {
      descStart = 1;
    } else {
      descStart = 0;
    }

    name = name.replace(/\s+(new|新)$/i, '').trim();
    if (!name) return null;

    const description = rawLines
      .slice(descStart)
      .filter((line) => line !== name)
      .join(' ')
      .trim();

    const iconNodes = Array.from(item.querySelectorAll('mat-icon, .mat-icon'));
    const hasCheckIcon = iconNodes.some((icon) => {
      const iconName = `${icon.getAttribute('fonticon') || ''} ${icon.getAttribute('data-mat-icon-name') || ''} ${icon.textContent || ''}`.toLowerCase();
      return /check|done|radio_button_checked/.test(iconName);
    });
    const normalizedActive = normalizeModelLabel(activeLabel).toLowerCase();
    const selected = item.getAttribute('aria-checked') === 'true' ||
      item.getAttribute('aria-selected') === 'true' ||
      item.classList.contains('selected') ||
      item.classList.contains('mdc-list-item--selected') ||
      hasCheckIcon ||
      (normalizedActive && normalizedActive === name.toLowerCase());

    return { name, description, selected, element: item };
  }

  function readMenuModels(doc = document, picker = null, activeLabel = '') {
    const nodes = queryModelMenuNodes(doc, picker);
    const items = [];
    const seen = new Set();
    for (const node of nodes) {
      const parsed = parseModelMenuItem(node, activeLabel);
      if (!parsed || seen.has(parsed.name)) continue;
      seen.add(parsed.name);
      items.push({
        name: parsed.name,
        description: parsed.description,
        selected: parsed.selected,
      });
    }
    return items;
  }

  function dispatchClickSequence(target) {
    if (!target) return;
    try { target.focus(); } catch {}
    const rect = target.getBoundingClientRect ? target.getBoundingClientRect() : { left: 0, top: 0, width: 0, height: 0 };
    const cx = rect.left + rect.width / 2;
    const cy = rect.top + rect.height / 2;
    for (const type of ['pointerdown', 'mousedown', 'pointerup', 'mouseup']) {
      try {
        target.dispatchEvent(new PointerEvent(type, { bubbles: true, cancelable: true, view: window, clientX: cx, clientY: cy }));
      } catch {
        try {
          target.dispatchEvent(new MouseEvent(type, { bubbles: true, cancelable: true, view: window, clientX: cx, clientY: cy }));
        } catch {
          // Ignore environments without MouseEvent/PointerEvent constructors.
        }
      }
    }
    try { target.click(); } catch {}
  }

  async function openModelMenu(picker) {
    if (!picker) return false;
    if (queryModelMenuNodes(document, picker).length > 0) return true;
    try { picker.click(); } catch {}
    if (await waitFor(() => readMenuModels(document, picker).length > 0, 700, 70)) {
      return true;
    }
    dispatchClickSequence(picker);
    if (await waitFor(() => readMenuModels(document, picker).length > 0, 1200, 70)) {
      return true;
    }
    const inner = picker.querySelector('.mdc-button__label, span, div');
    if (inner && inner !== picker) {
      dispatchClickSequence(inner);
      if (await waitFor(() => readMenuModels(document, picker).length > 0, 1000, 70)) {
        return true;
      }
    }
    return false;
  }

  async function closeModelMenu(picker) {
    document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', code: 'Escape', keyCode: 27, bubbles: true }));
    await new Promise((resolve) => setTimeout(resolve, 90));
    if (queryModelMenuNodes(document, picker).length > 0) {
      const backdrop = document.querySelector('.cdk-overlay-backdrop');
      if (backdrop && typeof backdrop.click === 'function') {
        backdrop.click();
        await new Promise((resolve) => setTimeout(resolve, 80));
      }
    }
    if (queryModelMenuNodes(document, picker).length > 0 && picker) {
      try { picker.click(); } catch {}
    }
  }

  async function waitFor(fn, timeoutMs, intervalMs = 100) {
    const deadline = Date.now() + timeoutMs;
    while (Date.now() < deadline) {
      const value = fn();
      if (value) return value;
      await new Promise((resolve) => setTimeout(resolve, intervalMs));
    }
    return null;
  }

  function countReplies(doc = document) {
    const selectors = [
      'model-response',
      "[data-test-id='model-response']",
      "ms-chat-turn[data-turn-role='Model']",
    ];
    for (const selector of selectors) {
      const nodes = doc.querySelectorAll(selector);
      if (nodes.length) return nodes.length;
    }
    return doc.querySelectorAll('message-content, .model-response-text').length;
  }

  function isSubmittedCheck(baseline, baselineCount = 0) {
    const input = findInput();
    const empty = !input || readInputValue(input).trim() === '';
    if (empty) return true;
    if (isGenerating()) return true;
    if (countReplies() > baselineCount) return true;
    const latest = findLatestReply();
    if (latest && latest !== baseline) return true;
    return false;
  }

  let activeWatch = null;
  let lastStateKey = '';

  function detectQuotaAndPlan(doc = document) {
    let plan = '';
    const planNodes = doc.querySelectorAll(
      "[data-test-id*='plan'], [class*='upsell'], [class*='subscription'], [aria-label*='Google AI'], bard-mode-switcher, header"
    );
    for (const node of planNodes) {
      const txt = `${node.getAttribute('aria-label') || ''} ${node.innerText || node.textContent || ''}`;
      if (/google ai ultra|\bultra\b/i.test(txt)) { plan = 'Google AI Ultra'; break; }
      if (/google ai pro|gemini advanced|\badvanced\b|\bpro\b/i.test(txt)) { plan = 'Google AI Pro'; }
      else if (/workspace/i.test(txt) && !plan) { plan = 'Google Workspace'; }
    }
    if (!plan) {
      const picker = findModelPickerButton(doc);
      const pTxt = picker ? readElementLabelText(picker) : '';
      if (/ultra/i.test(pTxt)) plan = 'Google AI Ultra';
      else if (/neon\s*高|\bpro\b|进阶/i.test(pTxt)) plan = 'Pro / 高级模型已启用';
      else if (pTxt) plan = 'Gemini 标准版';
    }

    let status = 'ok';
    let notice = '';
    let resetAt = '';
    const bannerNodes = doc.querySelectorAll("[role='alert'], [class*='quota'], [class*='limit'], [class*='rate-limit'], [data-test-id*='banner']");
    for (const banner of bannerNodes) {
      if (!isElementVisible(banner)) continue;
      const txt = normalizeModelLabel(banner.innerText || banner.textContent);
      if (!txt) continue;
      if (/已达到.*(?:上限|限额)|配额.*(?:用尽|上限)|quota|rate limit|too many requests|prompts remaining|还可以发送/i.test(txt)) {
        status = /上限|限额|用尽|rate limit|too many/i.test(txt) ? 'limited' : 'warning';
        notice = txt.slice(0, 180);
        const timeMatch = txt.match(/(\d{1,2}:\d{2}(?:\s?[AP]M)?|\d+\s?(?:小时|分钟|hours?|minutes?))/i);
        if (timeMatch) resetAt = timeMatch[0];
        break;
      }
    }
    return { plan, status, notice, resetAt };
  }

  function listAttachmentsFromDOM(doc = document) {
    const files = [];
    const seen = new Set();
    const selectors = [
      'uploader-file-preview',
      "[data-test-id*='file-preview']",
      'file-preview-chip',
      '.file-preview-container [class*="name"]',
      '.attachment-chip',
    ];
    for (const sel of selectors) {
      let nodes = [];
      try { nodes = doc.querySelectorAll(sel); } catch { continue; }
      for (const el of nodes) {
        if (!isElementVisible(el)) continue;
        const name = readElementLabelText(el);
        if (!name || seen.has(name)) continue;
        seen.add(name);
        files.push(name);
      }
    }
    return files;
  }

  function findWebToolButtons(doc = document) {
    const knownRe = /(deep research|深度研究|canvas|画布|create image|生成图片|guided learning|引导式学习)/i;
    const tools = [];
    const seen = new Set();
    const area = doc.querySelector('.input-area, input-container, rich-textarea')?.parentElement || doc;
    let btns = [];
    try { btns = Array.from(area.querySelectorAll("button, [role='button'], [role='menuitem'], [role='menuitemcheckbox']")); } catch { return []; }
    for (const btn of btns) {
      if (!isElementVisible(btn)) continue;
      const label = readElementLabelText(btn) || (btn.getAttribute('aria-label') || '').trim();
      if (!label || !knownRe.test(label) || seen.has(label)) continue;
      seen.add(label);
      const active = btn.getAttribute('aria-pressed') === 'true' ||
        btn.getAttribute('aria-checked') === 'true' ||
        btn.classList.contains('active') ||
        btn.classList.contains('selected');
      tools.push({ name: label, active, element: btn });
    }
    return tools;
  }

  function reportState(force = false) {
    let next = 'loading';
    if (location.hostname === 'accounts.google.com' || location.hostname === 'myaccount.google.com') {
      next = 'login';
    } else if (location.hostname === 'gemini.google.com' && findInput()) {
      next = 'ready';
    }
    const account = detectAccountInfo();
    const picker = findModelPickerButton();
    const currentModel = picker ? readElementLabelText(picker) : '';
    const quota = next === 'ready' ? detectQuotaAndPlan() : { plan: '', status: 'unknown', notice: '', resetAt: '' };
    const stateKey = `${next}|${location.href}|${account.email}|${currentModel}|${quota.status}|${quota.plan}`;
    if (force || stateKey !== lastStateKey) {
      lastStateKey = stateKey;
      emit({
        type: 'state',
        state: next,
        url: location.href,
        accountEmail: account.email,
        currentModel,
        plan: quota.plan,
        quotaStatus: quota.status,
        quotaNotice: quota.notice,
        quotaResetAt: quota.resetAt,
      });
    }
  }

  function tickWatch() {
    reportState(false);
    if (!activeWatch || activeWatch.settled) return;

    if (Date.now() - activeWatch.startedAt > 30 * 60 * 1000) {
      const turnId = activeWatch.turnId;
      activeWatch.settled = true;
      activeWatch = null;
      emit({ type: 'error', turnId, message: '网页对话超过 30 分钟，已停止等待' });
      return;
    }

    const reply = findLatestReply();
    if (!reply || reply === activeWatch.baseline) return;

    if (activeWatch.reply && activeWatch.reply !== reply) {
      activeWatch.lastText = '';
      activeWatch.lastThought = '';
      activeWatch.lastChange = Date.now();
    }
    activeWatch.reply = reply;

    const generating = isGenerating();
    const text = extractReplyText(reply);
    const thought = extractThoughtText(reply);
    if (text !== activeWatch.lastText || thought !== activeWatch.lastThought) {
      activeWatch.lastText = text;
      activeWatch.lastThought = thought;
      activeWatch.lastChange = Date.now();
      if (text || thought) {
        emit({ type: 'delta', turnId: activeWatch.turnId, text, thought, url: location.href });
      }
      return;
    }

    const silentFor = Date.now() - activeWatch.lastChange;
    const { options } = extractInteractiveOptions(reply, document);
    if (!generating && (text || options.length > 0) && silentFor >= 600) {
      const turnId = activeWatch.turnId;
      activeWatch.settled = true;
      activeWatch = null;
      emit({ type: 'done', turnId, text, thought, options, url: location.href });
    }
  }

  const observer = new MutationObserver(() => {
    tickWatch();
  });
  observer.observe(document, { childList: true, subtree: true, characterData: true });
  const timer = setInterval(tickWatch, 200);

  globalThis.__webeggBridge = {
    getMetadata() {
      const account = detectAccountInfo();
      const picker = findModelPickerButton();
      const currentModel = picker ? readElementLabelText(picker) : '';
      const quota = detectQuotaAndPlan();
      const attachments = listAttachmentsFromDOM();
      const webTools = findWebToolButtons().map((t) => ({ name: t.name, active: t.active }));
      return {
        url: location.href,
        accountEmail: account.email,
        currentModel,
        ready: location.hostname === 'gemini.google.com' && Boolean(findInput()),
        plan: quota.plan,
        quotaStatus: quota.status,
        quotaNotice: quota.notice,
        quotaResetAt: quota.resetAt,
        attachments,
        webTools,
      };
    },

    async triggerUpload(preferCodeImport = false) {
      const trigger = firstVisibleMatch(document, [
        'uploader button',
        'button.upload-card-button',
        "button[aria-label*='Add files' i]",
        "button[aria-label*='Upload' i]",
        "button[aria-label*='添加文件' i]",
        "button[aria-label*='上传' i]",
        ".input-area button:has(mat-icon[fonticon='add'])",
        ".input-area button:has(mat-icon[fonticon='add_circle'])",
      ]);
      if (trigger) {
        dispatchClickSequence(trigger);
        const menuMatched = await waitFor(() => {
          const items = Array.from(document.querySelectorAll(
            ".cdk-overlay-container [role='menuitem'], .cdk-overlay-container button.mat-mdc-menu-item, .cdk-overlay-container button"
          )).filter(isOverlayItemRenderable);
          if (!items.length) return null;
          if (preferCodeImport) {
            return items.find((i) => /导入代码|import code|上传代码|代码库/i.test(readElementLabelText(i))) ||
              items.find((i) => /上传文件|upload file|从设备上传|upload from computer/i.test(readElementLabelText(i))) ||
              items[0];
          }
          return items.find((i) => /上传文件|upload file|从设备上传|upload from computer/i.test(readElementLabelText(i))) || items[0];
        }, 1200, 60);
        if (menuMatched) {
          dispatchClickSequence(menuMatched);
          return { ok: true, clicked: true };
        }
      }
      const fileInput = document.querySelector("input[type='file']");
      if (fileInput) {
        fileInput.click();
        return { ok: true, clicked: true };
      }
      return { ok: false, clicked: false };
    },

    listAttachments() {
      return { ok: true, files: listAttachmentsFromDOM() };
    },

    clearAttachments() {
      let cleared = 0;
      const removeBtns = document.querySelectorAll(
        "uploader-file-preview button, [data-test-id*='file-preview'] button, file-preview-chip button, .attachment-chip button"
      );
      for (const btn of removeBtns) {
        if (!isElementVisible(btn)) continue;
        btn.click();
        cleared++;
      }
      return { ok: true, cleared };
    },

    listWebTools() {
      return {
        ok: true,
        tools: findWebToolButtons().map((t) => ({ name: t.name, active: t.active })),
      };
    },

    async toggleWebTool(targetName) {
      const wanted = String(targetName || '').trim().toLowerCase();
      let match = findWebToolButtons().find((t) => t.name.toLowerCase() === wanted || t.name.toLowerCase().includes(wanted));
      if (!match) {
        const toolsMenuBtn = firstVisibleMatch(document, [
          "button[aria-label*='Tools' i]",
          "button[aria-label*='工具' i]",
          "[data-test-id*='tool-drawer'] button",
        ]);
        if (toolsMenuBtn) {
          dispatchClickSequence(toolsMenuBtn);
          await new Promise((r) => setTimeout(r, 250));
          match = findWebToolButtons().find((t) => t.name.toLowerCase() === wanted || t.name.toLowerCase().includes(wanted));
        }
      }
      if (!match) {
        return { ok: false, error: `未找到 Gemini 网页工具「${targetName}」` };
      }
      dispatchClickSequence(match.element);
      await new Promise((r) => setTimeout(r, 200));
      return {
        ok: true,
        tools: findWebToolButtons().map((t) => ({ name: t.name, active: t.active })),
      };
    },

    detectQuotaAndPlan() {
      return detectQuotaAndPlan();
    },

    async clickOption(turnId, label) {
      const reply = findLatestReply();
      const { elements, options } = extractInteractiveOptions(reply, document);
      const wanted = normalizeModelLabel(label).toLowerCase();
      let idx = options.findIndex((opt) => opt.label.toLowerCase() === wanted);
      if (idx < 0) {
        idx = options.findIndex((opt) => opt.label.toLowerCase().includes(wanted) || wanted.includes(opt.label.toLowerCase()));
      }
      if (idx < 0 || !elements[idx]) {
        return { ok: false, clicked: false };
      }

      const baseline = findLatestReply();
      const baselineCount = countReplies();
      activeWatch = {
        turnId: String(turnId || ''),
        baseline,
        baselineCount,
        reply: null,
        lastText: '',
        lastThought: '',
        lastChange: Date.now(),
        startedAt: Date.now(),
        settled: false,
      };
      dispatchClickSequence(elements[idx]);
      return { ok: true, clicked: true };
    },

    async listModels() {
      const picker = await waitFor(() => findModelPickerButton(), 2500, 80);
      if (!picker) {
        return { ok: false, error: '未找到 Gemini 模型切换按钮', models: [] };
      }
      const current = readElementLabelText(picker);
      const wasOpen = queryModelMenuNodes(document, picker).length > 0;
      if (!wasOpen) {
        await openModelMenu(picker);
      }
      const models = readMenuModels(document, picker, current);
      if (!wasOpen) {
        await closeModelMenu(picker);
      }
      return {
        ok: models.length > 0,
        currentModel: current,
        models,
      };
    },

    async switchModel(targetName) {
      const wanted = String(targetName || '').trim().toLowerCase();
      if (!wanted) return { ok: false, error: '目标模型名称不能为空' };
      const picker = await waitFor(() => findModelPickerButton(), 2500, 80);
      if (!picker) {
        return { ok: false, error: '未找到 Gemini 模型切换按钮' };
      }
      const currentBefore = readElementLabelText(picker);
      if (currentBefore.toLowerCase() === wanted) {
        reportState(true);
        return { ok: true, currentModel: currentBefore };
      }

      const opened = await openModelMenu(picker);
      if (!opened) {
        return { ok: false, error: '未能打开模型选择菜单' };
      }
      const nodes = queryModelMenuNodes(document, picker);
      const parsedItems = [];
      let targetEl = null;
      let targetModelName = '';

      for (const node of nodes) {
        const parsed = parseModelMenuItem(node, currentBefore);
        if (!parsed) continue;
        parsedItems.push(parsed);
        const nameLower = parsed.name.toLowerCase();
        const fullLower = `${parsed.name} ${parsed.description}`.trim().toLowerCase();
        if (!targetEl && (nameLower === wanted || fullLower === wanted)) {
          targetEl = node;
          targetModelName = parsed.name;
        }
      }
      if (!targetEl) {
        for (const parsed of parsedItems) {
          const nameLower = parsed.name.toLowerCase();
          const fullLower = `${parsed.name} ${parsed.description}`.trim().toLowerCase();
          if (nameLower.includes(wanted) || fullLower.includes(wanted) || wanted.includes(nameLower)) {
            targetEl = parsed.element;
            targetModelName = parsed.name;
            break;
          }
        }
      }

      if (!targetEl) {
        const models = parsedItems.map((item) => ({
          name: item.name,
          description: item.description,
          selected: item.selected,
        }));
        await closeModelMenu(picker);
        return { ok: false, error: `未找到模型「${targetName}」`, models };
      }

      try {
        targetEl.click();
      } catch {
        dispatchClickSequence(targetEl);
      }

      await waitFor(() => {
        const now = readElementLabelText(picker);
        return now && now.toLowerCase() !== currentBefore.toLowerCase();
      }, 1500, 80);

      if (queryModelMenuNodes(document, picker).length > 0) {
        await closeModelMenu(picker);
      }

      const updated = readElementLabelText(picker) || targetModelName || targetName;
      const models = parsedItems.map((item) => ({
        name: item.name,
        description: item.description,
        selected: item.name.toLowerCase() === updated.toLowerCase(),
      }));
      reportState(true);
      return { ok: true, currentModel: updated, models };
    },

    async prepareInput() {
      if (isGenerating()) {
        await waitFor(() => !isGenerating(), 2500, 100);
        if (isGenerating()) {
          return { ok: false, error: 'Gemini 正在生成其他回复，请稍后重试' };
        }
      }
      const input = await waitFor(() => findInput(), 6000);
      if (!input) {
        return { ok: false, error: '未找到 Gemini 输入框，请确认已在 Gemini 对话页面完成登录' };
      }
      clearInput(input);
      input.focus();
      return { ok: true };
    },

    async ensureInput(expectedText) {
      const input = findInput();
      if (!input) {
        return { ok: false, error: '未找到 Gemini 输入框' };
      }
      const populated = await waitFor(() => readInputValue(input).trim().length > 0, 800, 80);
      if (!populated) {
        const applied = setInputFallback(input, String(expectedText || ''));
        if (!applied) {
          return { ok: false, error: '文本未能写入 Gemini 输入框' };
        }
      } else {
        input.dispatchEvent(new Event('input', { bubbles: true }));
      }
      input.focus();
      return { ok: true };
    },

    async clickSend(turnId) {
      const baseline = findLatestReply();
      const baselineCount = countReplies();
      activeWatch = {
        turnId: String(turnId || ''),
        baseline,
        baselineCount,
        reply: null,
        lastText: '',
        lastThought: '',
        lastChange: Date.now(),
        startedAt: Date.now(),
        settled: false,
      };

      const button = await waitFor(() => {
        const candidate = findSendButton();
        return isSendButtonReady(candidate) ? candidate : null;
      }, 5000);

      if (button) {
        button.click();
        const submitted = await waitFor(() => isSubmittedCheck(baseline, baselineCount), 1200, 100);
        if (submitted) {
          return { ok: true, submitted: true, needEnter: false };
        }
      }

      const input = findInput();
      if (input) input.focus();
      return { ok: true, submitted: false, needEnter: true };
    },

    async verifySubmitted() {
      const baseline = activeWatch ? activeWatch.baseline : null;
      const baselineCount = activeWatch ? (activeWatch.baselineCount || 0) : 0;
      let submitted = await waitFor(() => isSubmittedCheck(baseline, baselineCount), 1400, 100);
      if (submitted) {
        return { ok: true, submitted: true };
      }
      const retryBtn = findSendButton();
      if (isSendButtonReady(retryBtn)) {
        retryBtn.click();
        submitted = await waitFor(() => isSubmittedCheck(baseline, baselineCount), 1500, 100);
        if (submitted) {
          return { ok: true, submitted: true };
        }
      }
      return { ok: false, submitted: false };
    },

    stopGeneration() {
      activeWatch = null;
      const stopBtn = findStopButton();
      if (stopBtn) {
        stopBtn.click();
        return { ok: true, stopped: true };
      }
      return { ok: true, stopped: false };
    },

    startNewChat() {
      const button = firstVisibleMatch(document, [
        "[data-test-id='new-chat-button'] a",
        "[data-test-id='new-chat-button'] button",
        "button[data-test-id='expanded-button']",
        "a[aria-label*='New chat' i]",
        "button[aria-label*='New chat' i]",
        "a[aria-label*='新对话' i]",
        "button[aria-label*='新对话' i]",
        "button[aria-label*='发起新对话' i]",
        "button:has(mat-icon[fonticon='edit_square'])",
      ]);
      if (button) {
        button.click();
        return { ok: true, clicked: true, isRootApp: /^\/app\/?$/.test(location.pathname) };
      }
      return { ok: /^\/app\/?$/.test(location.pathname), clicked: false, isRootApp: /^\/app\/?$/.test(location.pathname) };
    },

    stopWatch() {
      activeWatch = null;
      return { ok: true };
    },

    destroy() {
      activeWatch = null;
      observer.disconnect();
      clearInterval(timer);
    },
  };

  reportState(true);
  return true;
})();
