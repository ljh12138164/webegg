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
      if (style.display === 'contents') return true;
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
    if (findStopButton(doc)) return true;
    const latest = findLatestReply(doc);
    if (!latest) return false;
    return Boolean(firstVisibleMatch(latest, [
      'mat-progress-bar',
      '[aria-busy="true"]',
      '.response-streaming',
    ], false));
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

  function readComposerText(input) {
    if (!input.isContentEditable) return readInputValue(input);
    const lines = [];
    let inline = '';
    for (const node of input.childNodes) {
      if (node.nodeName === 'DIV' || node.nodeName === 'P') {
        if (inline) {
          lines.push(inline);
          inline = '';
        }
        // Chromium uses a lone <br> to keep an empty editable line visible.
        const emptyLine = node.childNodes.length === 1 && node.firstChild.nodeName === 'BR';
        lines.push(emptyLine ? '' : node.innerText);
      } else if (node.nodeName === 'BR') {
        lines.push(inline);
        inline = '';
      } else {
        inline += node.innerText ?? node.textContent ?? '';
      }
    }
    if (inline) lines.push(inline);
    return lines.join('\n');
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
      let raw = String(code.textContent || '').trim();
      const lang = `${block.className || ''} ${code.className || ''}`.toLowerCase();
      if (!raw) return;
      if (/^```/.test(raw)) {
        block.textContent = `\n${raw}\n`;
        return;
      }
      const headerMatch = raw.match(/^(?:webegg|json)\r?\n(\{[\s\S]*\})$/i);
      if (headerMatch) {
        raw = headerMatch[1].trim();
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
      'header a[aria-label*="@"]',
      'header button[aria-label*="@"]',
      'header img[alt*="@"]',
      'header [data-email]',
    ];
    let fallbackLabel = '';
    for (const selector of selectors) {
      let nodes = [];
      try { nodes = doc.querySelectorAll(selector); } catch { continue; }
      for (const el of nodes) {
        if (!isElementVisible(el)) continue;
        const label = `${el.getAttribute('aria-label') || ''} ${el.getAttribute('title') || ''} ${el.getAttribute('alt') || ''} ${el.getAttribute('data-email') || ''} ${el.textContent || ''}`.trim();
        if (!label) continue;
        if (!fallbackLabel) fallbackLabel = label;
        const emailMatch = label.match(/[a-zA-Z0-9._%+-]+@[a-zA-Z0-9.-]+\.[a-zA-Z]{2,}/);
        if (emailMatch) {
          return { email: emailMatch[0], label };
        }
      }
    }
    try {
      const wizEmail = globalThis.WIZ_global_data && typeof globalThis.WIZ_global_data.oPEP7c === 'string'
        ? globalThis.WIZ_global_data.oPEP7c.trim()
        : '';
      if (/^[a-zA-Z0-9._%+-]+@[a-zA-Z0-9.-]+\.[a-zA-Z]{2,}$/.test(wizEmail)) {
        return { email: wizEmail, label: fallbackLabel || wizEmail };
      }
    } catch {}
    return { email: '', label: fallbackLabel };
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
      .replace(/\b(keyboard_arrow_down|arrow_drop_down|arrow_right|chevron_right|navigate_next|expand_more|expand_less|check|check_circle|done|radio_button_checked|auto_awesome|neurology|psychology)\b/gi, '')
      .replace(/\s+/g, ' ')
      .trim();
  }

  const NON_LABEL_ICON_SELECTOR = 'mat-icon, .mat-icon, svg, .mat-mdc-button-ripple, .mat-mdc-button-persistent-ripple, .mat-mdc-focus-indicator, .mat-mdc-button-touch-target';

  function readVisibleTextNodes(el) {
    if (!el) return '';
    try {
      const doc = el.ownerDocument || document;
      const walker = doc.createTreeWalker(el, NodeFilter.SHOW_TEXT, {
        acceptNode(node) {
          const parent = node.parentElement;
          if (!parent) return NodeFilter.FILTER_REJECT;
          if (parent.closest(NON_LABEL_ICON_SELECTOR)) return NodeFilter.FILTER_REJECT;
          if (!isElementVisible(parent)) return NodeFilter.FILTER_REJECT;
          return NodeFilter.FILTER_ACCEPT;
        },
      });
      const parts = [];
      let current;
      while ((current = walker.nextNode())) {
        const chunk = String(current.nodeValue || '').trim();
        if (chunk) parts.push(chunk);
      }
      return normalizeModelLabel(parts.join(' '));
    } catch {
      return '';
    }
  }

  function readElementLabelText(el) {
    if (!el) return '';
    if (el.isConnected) {
      const visible = readVisibleTextNodes(el);
      if (visible) return visible;
      const aria = normalizeModelLabel(el.getAttribute('aria-label') || el.getAttribute('title') || '');
      if (aria) {
        return aria.replace(/^(?:切换模型|选择模型|当前模型|switch model|select model|current model)\s*[:：\-]?\s*/i, '').trim();
      }
    }
    const clone = stripNonLabelNodes(el);
    return normalizeModelLabel(clone ? (clone.innerText || clone.textContent) : (el.innerText || el.textContent));
  }

  const THINKING_TRIGGER_RE = /(?:思考等级|思考程度|思考深度|推理程度|推理深度|thinking\s*(?:level|depth|effort|budget)|reasoning\s*(?:level|effort))/i;
  const THINKING_OPTION_RE = /^(?:自动|auto|dynamic|默认|default|关闭|off|最小|最低|极简|minimal|低|low|中|中等|medium|高|较高|high|最高|max|深度)$/i;
  const MODEL_NAME_SUBLABEL_RE = /\b(?:hydrogen|neon|carbon|flash|pro|ultra|gemini|2\.\d|3\.\d|4(?:\s|$|\.\d))\b/i;
  const EXCLUDED_PICKER_RE = /send|发送|stop|停止|mic|麦克风|语音|upload|上传|add files|添加文件|tools|工具|canvas|画布|new chat|新对话|问问\s*gemini|ask\s*gemini|升级|upgrade|google 账号|google account|menu|菜单|settings|设置|元素周期表|periodic\s*table|思考等级|思考程度|思考深度|推理程度|thinking\s*(?:level|depth|effort)|reasoning\s*(?:level|effort)/i;
  const EXCLUDED_MENU_ITEM_RE = /^(?:问问\s*gemini|ask\s*gemini|关闭|close|取消|cancel|知道了|got\s*it|跳过|skip|升级|upgrade|google ai|learn more|了解更多|管理|manage|隐私|privacy|条款|terms|反馈|feedback|设置|settings|帮助|help|关于|about|列表视图|网格视图|list\s*view|grid\s*view)$/i;
  const NON_MODEL_ITEM_RE = /(?:元素周期表|periodic\s*table|查看.*周期表|了解.*模型|模型命名|了解更多|learn\s*more|管理订阅|manage\s+(?:plan|subscription)|帮助中心|help\s*center|获取帮助|get\s*help|问问\s*gemini|ask\s*gemini|列表视图|网格视图|list\s*view|grid\s*view)/i;
  const GENERIC_BRAND_RE = /^(?:gemini|google gemini)$/i;

  function isInExcludedPickerZone(btn) {
    return Boolean(btn && btn.closest && btn.closest(
      'side-navigation, mat-sidenav, nav, .sidenav, conversation-history, conversations-list, model-response, user-query, suggested-prompts, .suggested-prompts, zero-state, .zero-state, [data-test-id*="history"], [data-test-id*="conversation"]'
    ));
  }

  function isValidModelPickerCandidate(btn, allowBrandPill = false) {
    if (!btn || !isElementVisible(btn)) return false;
    if (isInExcludedPickerZone(btn)) return false;
    const label = (btn.getAttribute('aria-label') || '').toLowerCase();
    const txt = readElementLabelText(btn);
    if (EXCLUDED_PICKER_RE.test(label) || EXCLUDED_PICKER_RE.test(txt)) return false;
    if (!allowBrandPill && GENERIC_BRAND_RE.test(txt)) return false;
    return Boolean(txt || /model|模型|mode|模式/i.test(label));
  }

  function findModelPickerButton(doc = document) {
    const primarySelectors = [
      'button[data-test-id="bard-mode-menu-button"]',
      '[data-test-id="bard-mode-menu-button"] button',
      'bard-mode-switcher button',
      'bard-mode-switcher [role="button"]',
      'button[data-testid="model-switcher-button"]',
      'model-picker button',
      'model-picker [role="button"]',
      'button.input-area-switch',
      'button.logo-pill-btn[aria-haspopup]',
    ];
    for (const selector of primarySelectors) {
      let nodes;
      try { nodes = doc.querySelectorAll(selector); } catch { continue; }
      for (const btn of nodes) {
        if (isValidModelPickerCandidate(btn, false)) return btn;
      }
    }

    const secondarySelectors = [
      '.input-area button[aria-haspopup="menu"]',
      '.input-area button[aria-haspopup="listbox"]',
      'input-container button[aria-haspopup="menu"]',
      'input-container button[aria-haspopup="listbox"]',
      'button[aria-label*="model" i]',
      'button[aria-label*="模型" i]',
      'button.logo-pill-btn',
    ];
    for (const selector of secondarySelectors) {
      let nodes;
      try { nodes = doc.querySelectorAll(selector); } catch { continue; }
      for (const btn of nodes) {
        if (isValidModelPickerCandidate(btn, false)) return btn;
      }
    }

    // Heuristic fallback: visible trigger matching known Gemini model/mode labels in relevant input/header zones.
    const candidates = Array.from(doc.querySelectorAll('button, [role="button"]'));
    for (const btn of candidates) {
      if (!isElementVisible(btn)) continue;
      if (isInExcludedPickerZone(btn)) continue;
      const txt = readElementLabelText(btn);
      const label = (btn.getAttribute('aria-label') || '').toLowerCase();
      if (!txt || txt.length > 48) continue;
      if (EXCLUDED_PICKER_RE.test(label) || EXCLUDED_PICKER_RE.test(txt)) continue;
      if (/^(工具|canvas|画布|deep research|深度研究|\+)$/i.test(txt)) continue;
      const inPickerArea = Boolean(btn.closest('bard-mode-switcher, model-picker, .input-area, input-container, .input-area-container'));
      const inTopBar = Boolean(btn.closest('header, top-bar')) && Boolean(btn.getAttribute('aria-haspopup'));
      if (!inPickerArea && !inTopBar) continue;
      if (/\b(flash|pro|thinking|deep|reasoning|neon|hydrogen|carbon|ultra|plus|fast|auto|2\.5|2\.0|3\.|4\.)\b|快速|思考|进阶|推理|自动|日常帮助|更深入的分析|代码和复杂工作/i.test(`${txt} ${label}`)) {
        return btn;
      }
    }

    // Last resort: logo-pill-btn even if showing generic brand label when it has a popup menu.
    const brandFallback = firstVisibleMatch(doc, ['button.logo-pill-btn[aria-haspopup]', 'bard-mode-switcher button']);
    if (brandFallback && isValidModelPickerCandidate(brandFallback, true)) {
      return brandFallback;
    }
    return null;
  }

  function findStandaloneThinkingButton(doc = document, picker = null) {
    const selectors = [
      'button[aria-label*="思考程度" i]',
      'button[aria-label*="思考深度" i]',
      'button[aria-label*="thinking level" i]',
      'button[aria-label*="thinking effort" i]',
      'button[aria-label*="reasoning effort" i]',
      'button[aria-label*="思考" i]',
      'button[aria-label*="thinking" i]',
      '.input-area button',
      'input-container button',
      'bard-mode-switcher button',
    ];
    for (const selector of selectors) {
      let nodes;
      try { nodes = doc.querySelectorAll(selector); } catch { continue; }
      for (const btn of nodes) {
        if (picker && (btn === picker || picker.contains(btn) || btn.contains(picker))) continue;
        if (!isElementVisible(btn)) continue;
        const txt = readElementLabelText(btn);
        const aria = btn.getAttribute('aria-label') || '';
        if (THINKING_TRIGGER_RE.test(txt) || THINKING_TRIGGER_RE.test(aria) ||
            (/(?:思考|thinking|推理|reasoning)/i.test(aria) && Boolean(btn.getAttribute('aria-haspopup'))) ||
            (/^思考\s*[·:：]\s*(?:自动|auto|低|low|中|medium|高|high)$/i.test(txt)) ||
            (/^(?:低|low|中|medium|高|high)$/i.test(txt) && Boolean(btn.getAttribute('aria-haspopup')))) {
          return btn;
        }
      }
    }
    return null;
  }

  const SEMANTIC_MENU_ITEM_SELECTOR = [
    'gem-menu-item',
    '.bard-mode-list-button',
    '[role="menuitemradio"]',
    '[role="menuitem"]',
    '[role="menuitemcheckbox"]',
    '[role="option"]',
    '[role="radio"]',
    '[role="tab"]',
    'button.mat-mdc-menu-item',
    'mat-button-toggle button',
  ].join(', ');
  const MENU_ITEM_SELECTOR = SEMANTIC_MENU_ITEM_SELECTOR + ', button';

  function hasRenderableMenuItems(root, picker = null) {
    return queryPaneMenuNodes(root, picker).length > 0;
  }

  function isScopeVisible(el) {
    if (!el) return false;
    try {
      const style = getComputedStyle(el);
      return style.display !== 'none' && style.visibility !== 'hidden' && style.opacity !== '0';
    } catch {
      return true;
    }
  }

  function queryPaneMenuNodes(scopeRoot, picker = null) {
    if (!scopeRoot) return [];
    let raw = [];
    try {
      raw = Array.from(scopeRoot.querySelectorAll(SEMANTIC_MENU_ITEM_SELECTOR));
      if (raw.length === 0) {
        raw = Array.from(scopeRoot.querySelectorAll('button'));
      }
    } catch {
      return [];
    }
    const isGemMenu = scopeRoot.tagName && scopeRoot.tagName.toUpperCase() === 'GEM-MENU';
    const visible = [];
    const seen = new Set();
    for (const node of raw) {
      if (seen.has(node)) continue;
      if (picker && (node === picker || picker.contains(node))) continue;
      if (isGemMenu && node.closest && node.closest('gem-menu') !== scopeRoot) continue;
      if (!isOverlayItemRenderable(node)) continue;
      seen.add(node);
      visible.push(node);
    }
    // If a wrapper node contains nested interactive buttons/radios inside the same list, keep leaf controls.
    return visible.filter((node) => !visible.some((other) => other !== node && node.contains(other)));
  }

  function isPeriodicOrDialogScope(el) {
    return Boolean(el && el.closest && el.closest('[role="dialog"], mat-dialog-container, [class*="periodic" i], [data-test-id*="periodic" i]'));
  }

  function queryModelMenuNodes(doc = document, picker = null) {
    const scopes = Array.from(doc.querySelectorAll('gem-menu, .cdk-overlay-container .cdk-overlay-pane, bard-mode-switcher, model-picker'));
    const results = [];
    const seenEl = new Set();
    for (const scope of scopes) {
      if (!isScopeVisible(scope) || isPeriodicOrDialogScope(scope)) continue;
      for (const node of queryPaneMenuNodes(scope, picker)) {
        if (seenEl.has(node) || isPeriodicOrDialogScope(node)) continue;
        seenEl.add(node);
        results.push(node);
      }
    }
    return results;
  }

  function queryOpenOverlayMenuNodes(doc = document, picker = null) {
    const panes = Array.from(doc.querySelectorAll('gem-menu, .cdk-overlay-container .cdk-overlay-pane'));
    const results = [];
    const seenEl = new Set();
    for (const pane of panes) {
      if (!isScopeVisible(pane) || isPeriodicOrDialogScope(pane)) continue;
      for (const node of queryPaneMenuNodes(pane, picker)) {
        if (seenEl.has(node) || isPeriodicOrDialogScope(node)) continue;
        seenEl.add(node);
        results.push(node);
      }
    }
    return results;
  }

  function findModelOverlayPane(doc = document, picker = null) {
    if (picker && picker.getAttribute) {
      const ctrlId = picker.getAttribute('aria-controls');
      if (ctrlId) {
        const controlled = doc.getElementById(ctrlId);
        if (controlled && isScopeVisible(controlled) && !isPeriodicOrDialogScope(controlled) && hasRenderableMenuItems(controlled, picker)) {
          return controlled;
        }
      }
    }
    if (picker?.getAttribute('aria-expanded') === 'false') return null;
    const candidates = Array.from(doc.querySelectorAll('gem-menu, .cdk-overlay-container .cdk-overlay-pane'))
      .filter((pane) => isScopeVisible(pane) && !isPeriodicOrDialogScope(pane));
    for (let i = candidates.length - 1; i >= 0; i--) {
      const pane = candidates[i];
      if (!hasRenderableMenuItems(pane, picker)) continue;
      if (pane.querySelector('[data-mode-id], [data-test-id*="bard-mode"], .bard-mode-list-button')) return pane;
    }
    return null;
  }

  function isOverlayItemRenderable(el) {
    if (!el) return false;
    try {
      const style = getComputedStyle(el);
      if (style.display === 'none' || style.visibility === 'hidden') return false;
      if (style.display === 'contents') return true;
      const rect = el.getBoundingClientRect();
      return rect.width > 0 && rect.height > 0;
    } catch {
      return true;
    }
  }

  function readOverlayLines(item) {
    if (!item) return [];
    if (item.isConnected) {
      try {
        const doc = item.ownerDocument || document;
        const walker = doc.createTreeWalker(item, NodeFilter.SHOW_TEXT, {
          acceptNode(node) {
            const parent = node.parentElement;
            if (!parent) return NodeFilter.FILTER_REJECT;
            if (parent.closest(NON_LABEL_ICON_SELECTOR)) return NodeFilter.FILTER_REJECT;
            if (!isElementVisible(parent)) return NodeFilter.FILTER_REJECT;
            return NodeFilter.FILTER_ACCEPT;
          },
        });
        const entries = [];
        let hasRects = false;
        let current;
        while ((current = walker.nextNode())) {
          const chunk = normalizeModelLabel(current.nodeValue || '');
          if (!chunk) continue;
          let top = null;
          try {
            const range = doc.createRange();
            range.selectNodeContents(current);
            const rect = range.getBoundingClientRect();
            if (rect && (rect.width > 0 || rect.height > 0)) {
              top = rect.top;
              hasRects = true;
            }
          } catch {}
          const block = current.parentElement.closest('div, p, li, h1, h2, h3, h4, h5, h6, section, [class*="title"], [class*="desc"]') || current.parentElement;
          entries.push({ chunk, top, block });
        }
        if (entries.length > 0 && hasRects) {
          const lines = [];
          let curTop = null;
          let curParts = [];
          for (const entry of entries) {
            if (curParts.length === 0) {
              curTop = entry.top;
              curParts.push(entry.chunk);
              continue;
            }
            if (entry.top !== null && curTop !== null && Math.abs(entry.top - curTop) <= 6) {
              curParts.push(entry.chunk);
            } else {
              const joined = normalizeModelLabel(curParts.join(' '));
              if (joined) lines.push(joined);
              curTop = entry.top;
              curParts = [entry.chunk];
            }
          }
          if (curParts.length > 0) {
            const joined = normalizeModelLabel(curParts.join(' '));
            if (joined) lines.push(joined);
          }
          if (lines.length > 0) return lines;
        }
        if (entries.length > 0) {
          const lines = [];
          let curBlock = null;
          let curParts = [];
          for (const entry of entries) {
            if (curParts.length === 0 || entry.block === curBlock) {
              curBlock = entry.block;
              curParts.push(entry.chunk);
            } else {
              const joined = normalizeModelLabel(curParts.join(' '));
              if (joined) lines.push(joined);
              curBlock = entry.block;
              curParts = [entry.chunk];
            }
          }
          if (curParts.length > 0) {
            const joined = normalizeModelLabel(curParts.join(' '));
            if (joined) lines.push(joined);
          }
          if (lines.length > 0) return lines;
        }
      } catch {}
    }
    const clone = stripNonLabelNodes(item);
    return String((clone ? (clone.innerText || clone.textContent) : (item.innerText || item.textContent)) || '')
      .split(/\r?\n/)
      .map((line) => normalizeModelLabel(line))
      .filter(Boolean);
  }

  function readEffectiveOpacity(el) {
    if (!el) return 1;
    let minOpacity = 1;
    try {
      const own = Number.parseFloat(getComputedStyle(el).opacity || '1');
      if (!Number.isNaN(own)) minOpacity = Math.min(minOpacity, own);
      const labelEl = el.querySelector('.mode-title, .gds-label-l, [data-test-id*="title"], [class*="title"], span');
      if (labelEl) {
        const inner = Number.parseFloat(getComputedStyle(labelEl).opacity || '1');
        if (!Number.isNaN(inner)) minOpacity = Math.min(minOpacity, inner);
      }
    } catch {}
    return minOpacity;
  }

  function isMenuItemDisabled(item, siblingMaxOpacity = 1) {
    if (!item) return { disabled: false, reason: '' };
    const candidates = [item];
    const control = item.closest && item.closest('[role="menuitem"], [role="menuitemradio"], [role="option"], .bard-mode-list-button, button');
    if (control && control !== item) candidates.push(control);

    let disabled = false;
    let reason = '';
    for (const el of candidates) {
      if (el.disabled === true || el.hasAttribute('disabled') || el.getAttribute('aria-disabled') === 'true' || el.getAttribute('data-disabled') === 'true') {
        disabled = true;
      }
      const cls = String(el.className || '');
      if (/(?:^|[\s_-])disabled(?:$|[\s_-])|mdc-list-item--disabled|mat-mdc-menu-item--disabled/i.test(cls)) {
        disabled = true;
      }
      try {
        const style = getComputedStyle(el);
        if (style.pointerEvents === 'none' || style.cursor === 'not-allowed') {
          disabled = true;
        }
      } catch {}
    }

    const itemOpacity = readEffectiveOpacity(item);
    if (siblingMaxOpacity > 0.85 && itemOpacity <= 0.58) {
      disabled = true;
    }

    const modeAttr = `${item.getAttribute('data-mode-id') || ''} ${item.getAttribute('data-test-id') || ''}`.toLowerCase();
    if (modeAttr.includes('upsell')) {
      disabled = true;
      if (!reason) reason = '需升级套餐';
    }

    const icons = Array.from(item.querySelectorAll('mat-icon, .mat-icon'));
    for (const icon of icons) {
      const iconName = `${icon.getAttribute('fonticon') || ''} ${icon.getAttribute('data-mat-icon-name') || ''} ${icon.textContent || ''}`.toLowerCase();
      if (/\b(?:lock|lock_outline|lock_person|block|do_not_disturb|workspace_premium)\b/.test(iconName)) {
        disabled = true;
        if (/workspace_premium|lock/.test(iconName) && !reason) reason = '需升级或未解锁';
      }
    }

    const fullText = readOverlayLines(item).join(' ');
    if (/(?:已达上限|已用完|额度已满|达到.*上限|reached.*limit|quota.*exceeded)/i.test(fullText)) {
      disabled = true;
      reason = '已达额度上限';
    } else if (/(?:需升级|升级.*使用|升级.*解锁|upgrade\s+to\s+use|requires?\s+google\s+ai)/i.test(fullText)) {
      disabled = true;
      reason = '需升级套餐';
    } else if (/(?:暂不可用|不可用|currently\s+unavailable|\bunavailable\b)/i.test(fullText)) {
      disabled = true;
      reason = '当前不可用';
    } else {
      const innerUpgrade = item.querySelector('button, [role="button"], .badge, [class*="badge"], [class*="chip"]');
      if (innerUpgrade && innerUpgrade !== item && /^(?:升级|upgrade|pro|ultra)$/i.test(readElementLabelText(innerUpgrade))) {
        if (/^(?:升级|upgrade)$/i.test(readElementLabelText(innerUpgrade))) {
          disabled = true;
          reason = '需升级套餐';
        }
      }
    }

    if (disabled && !reason) {
      reason = '当前不可用';
    }
    return { disabled, reason };
  }

  function hasSelectedState(item) {
    const iconNodes = Array.from(item.querySelectorAll('mat-icon, .mat-icon'));
    const hasCheckIcon = iconNodes.some((icon) => {
      const iconName = `${icon.getAttribute('fonticon') || ''} ${icon.getAttribute('data-mat-icon-name') || ''} ${icon.textContent || ''}`.toLowerCase();
      return /check|done|radio_button_checked/.test(iconName);
    });
    return item.getAttribute('aria-checked') === 'true' ||
      item.getAttribute('aria-selected') === 'true' ||
      item.getAttribute('aria-pressed') === 'true' ||
      item.classList.contains('selected') ||
      item.classList.contains('mdc-list-item--selected') ||
      hasCheckIcon;
  }

  function isSubmenuArrowTrigger(item) {
    if (item.getAttribute('aria-haspopup') === 'menu' || item.getAttribute('aria-haspopup') === 'true') {
      return true;
    }

    const icons = Array.from(item.querySelectorAll('mat-icon, .mat-icon'));
    return icons.some((icon) => {
      const iconName = `${icon.getAttribute('fonticon') || ''} ${icon.getAttribute('data-mat-icon-name') || ''} ${icon.textContent || ''}`.toLowerCase();
      return /chevron_right|arrow_right|navigate_next/.test(iconName);
    });
  }

  function extractThinkingTriggerInfo(item) {
    const val = (item.getAttribute('value') || '').toLowerCase();
    const rawLines = readOverlayLines(item);
    const aria = normalizeModelLabel(item.getAttribute('aria-label') || '');
    const joined = `${rawLines.join(' ')} ${aria}`.trim();
    if (!joined && val !== 'thinking_level') return null;
    const mentionsThinking = val === 'thinking_level' || THINKING_TRIGGER_RE.test(joined) || (isSubmenuArrowTrigger(item) && /思考|thinking|推理|reasoning/i.test(joined));
    if (!mentionsThinking) return null;
    let currentValue = '';
    for (const line of rawLines) {
      if (THINKING_OPTION_RE.test(line)) {
        currentValue = line;
        break;
      }
      const colonMatch = line.match(/(?:思考等级|思考程度|思考深度|推理程度|thinking\s*(?:level|depth|effort)|reasoning\s*(?:level|effort))\s*[:：·\-|]\s*(.+)$/i);
      if (colonMatch && colonMatch[1]) {
        currentValue = colonMatch[1].trim();
        break;
      }
    }
    return {
      element: item,
      currentValue,
      label: rawLines[0] || aria,
      controlsId: item.getAttribute('aria-controls') || '',
    };
  }

  function parseThinkingMenuItem(item, hintValue = '') {
    const tag = (item.tagName || '').toLowerCase();
    if (tag === 'a' && item.getAttribute('href')) return null;
    const labelEl = item.querySelector('.label-container .label, .label');
    const subEl = item.querySelector('.label-container .sublabel, .sublabel');
    const rawLines = readOverlayLines(item);
    const primaryText = labelEl ? readElementLabelText(labelEl) : (rawLines[0] || '');
    const subText = subEl ? readElementLabelText(subEl) : rawLines.slice(1).join(' ').trim();
    if (!primaryText) return null;
    const fullText = `${primaryText} ${subText}`.trim();
    if (THINKING_TRIGGER_RE.test(primaryText) && !subText) return null;
    if (/^(返回|back|升级|upgrade|google ai|learn more|了解更多|管理|manage)/i.test(fullText)) return null;
    const name = primaryText.replace(/\s+(new|新)$/i, '').trim();
    if (!name) return null;
    const description = subText && subText !== name ? subText : '';
    const selected = Boolean(hasSelectedState(item) ||
      (hintValue && normalizeModelLabel(hintValue).toLowerCase() === name.toLowerCase()));
    return { name, description, selected, element: item };
  }

  function parseModelMenuItem(item, activeLabel = '', siblingMaxOpacity = 1) {
    const tag = (item.tagName || '').toLowerCase();
    if ((tag === 'a' && item.getAttribute('href')) || item.querySelector('a[href]')) {
      return null;
    }
    if ((item.getAttribute('value') || '').toLowerCase() === 'thinking_level') {
      return null;
    }
    const iconText = Array.from(item.querySelectorAll('mat-icon, .mat-icon'))
      .map((icon) => `${icon.getAttribute('fonticon') || ''} ${icon.getAttribute('data-mat-icon-name') || ''} ${icon.textContent || ''}`)
      .join(' ')
      .toLowerCase();
    if (/\b(?:open_in_new|help_outline|help|info|close)\b/.test(iconText)) {
      return null;
    }
    const rawLines = readOverlayLines(item);
    if (!rawLines.length) return null;

    const fullText = rawLines.join(' ');
    if (fullText.length > 140) return null;
    if (EXCLUDED_MENU_ITEM_RE.test(rawLines[0]) || NON_MODEL_ITEM_RE.test(fullText) || (/^(升级|upgrade|google ai|learn more|了解更多|管理|manage)/i.test(fullText) && rawLines.length <= 2)) {
      return null;
    }
    if (extractThinkingTriggerInfo(item)) {
      return null;
    }

    const labelEl = item.querySelector('.label-container .label, .mode-title, .gds-label-l, [data-test-id*="title"], [class*="mode-title"], [class*="model-name"], .label');
    const subEl = item.querySelector('.label-container .sublabel, .sublabel, [class*="mode-desc"], [class*="subtitle"]');
    let primaryLabel = labelEl ? readElementLabelText(labelEl) : '';
    let sublabel = subEl ? readElementLabelText(subEl) : '';
    if (!primaryLabel) {
      const firstIsBadge = rawLines.length > 1 && /^(new|新|beta|preview|pro)$/i.test(rawLines[0]);
      primaryLabel = firstIsBadge ? rawLines[1] : rawLines[0];
      if (!sublabel) {
        sublabel = rawLines.slice(firstIsBadge ? 2 : 1).filter((line) => line !== primaryLabel).join(' ').trim();
      }
    } else if (!sublabel) {
      sublabel = rawLines.filter((line) => line !== primaryLabel).join(' ').trim();
    }

    primaryLabel = primaryLabel.replace(/\s+(new|新)$/i, '').trim();
    sublabel = sublabel.replace(/\s+(new|新)$/i, '').trim();
    if (!primaryLabel) return null;

    let name = primaryLabel;
    let description = sublabel;
    if (sublabel && MODEL_NAME_SUBLABEL_RE.test(sublabel) && !MODEL_NAME_SUBLABEL_RE.test(primaryLabel)) {
      name = sublabel;
      description = primaryLabel;
    }

    if (isPeriodicOrDialogScope(item)) return null;
    // Exclude periodic table tiles such as "1 / H", "2 / He", "3 / Li", "4 / Be" unless a real mode id is present.
    const hasModelAttr = Boolean(item.getAttribute('data-mode-id') || item.classList?.contains('bard-mode-list-button'));
    if (!hasModelAttr && (/^\d{1,3}$/.test(primaryLabel) && /^[A-Za-z]{1,3}$/.test(sublabel) || /^\d{1,3}\s+[A-Z][a-z]{0,2}$/.test(fullText))) {
      return null;
    }

    if (!name || THINKING_TRIGGER_RE.test(name) || EXCLUDED_MENU_ITEM_RE.test(name) || NON_MODEL_ITEM_RE.test(name)) return null;

    const disabledInfo = isMenuItemDisabled(item, siblingMaxOpacity);
    const normalizedActive = normalizeModelLabel(activeLabel).toLowerCase();
    const activeMatches = Boolean(
      normalizedActive &&
      !GENERIC_BRAND_RE.test(normalizedActive) &&
      (normalizedActive === name.toLowerCase() ||
        name.toLowerCase().includes(normalizedActive) ||
        normalizedActive.includes(name.toLowerCase()))
    );
    const explicitSelected = hasSelectedState(item);
    const selected = explicitSelected || (!disabledInfo.disabled && activeMatches);

    return {
      name,
      description,
      selected,
      explicitSelected,
      disabled: disabledInfo.disabled,
      disabledReason: disabledInfo.reason,
      element: item,
    };
  }

  function readMenuContent(doc = document, picker = null, activeLabel = '', scopePane = null) {
    const nodes = scopePane ? queryPaneMenuNodes(scopePane, picker) : queryModelMenuNodes(doc, picker);
    const siblingMaxOpacity = nodes.reduce((max, n) => Math.max(max, readEffectiveOpacity(n)), 0);
    const models = [];
    const seenModels = new Set();
    const inlineThinking = [];
    const seenThinking = new Set();
    let thinkingTrigger = null;

    for (const node of nodes) {
      const trig = extractThinkingTriggerInfo(node);
      if (trig) {
        if (!thinkingTrigger) thinkingTrigger = trig;
        continue;
      }
      const inThinkingGroup = Boolean(node.closest('[aria-label*="思考" i], [aria-label*="thinking" i], [aria-label*="推理" i], [aria-label*="reasoning" i]'));
      const inThinkingControlGroup = Boolean(node.closest('mat-button-toggle-group, [role="radiogroup"], [role="tablist"]'));
      const isModelRow = node.classList && node.classList.contains('bard-mode-list-button');
      const rawLines = readOverlayLines(node);
      const firstLine = rawLines[0] || '';
      const isInlineThinking = !isModelRow && (
        inThinkingGroup ||
        (THINKING_OPTION_RE.test(firstLine) && (
          inThinkingControlGroup ||
          (rawLines.length === 1 && !/^(自动|auto|默认|default|思考|thinking|fast|快速|pro)$/i.test(firstLine))
        ))
      );
      if (isInlineThinking) {
        const parsedT = parseThinkingMenuItem(node, '');
        if (parsedT && !seenThinking.has(parsedT.name)) {
          seenThinking.add(parsedT.name);
          inlineThinking.push(parsedT);
        }
        continue;
      }
      const parsed = parseModelMenuItem(node, activeLabel, siblingMaxOpacity);
      if (!parsed || seenModels.has(parsed.name)) continue;
      seenModels.add(parsed.name);
      models.push(parsed);
    }
    if (models.some((m) => m.explicitSelected)) {
      for (const m of models) {
        m.selected = Boolean(m.explicitSelected);
      }
    }
    return { nodes, models, inlineThinking, thinkingTrigger };
  }

  function readMenuModels(doc = document, picker = null, activeLabel = '', scopePane = null) {
    return readMenuContent(doc, picker, activeLabel, scopePane).models.map((item) => ({
      name: item.name,
      description: item.description,
      selected: item.selected,
      disabled: item.disabled,
      disabledReason: item.disabledReason,
    }));
  }

  async function readThinkingSubmenu(triggerInfo, existingNodes, doc = document, picker = null) {
    if (!triggerInfo || !triggerInfo.element) return { currentThinkingLevel: '', thinkingLevels: [] };
    const beforeSet = new Set(existingNodes || []);
    const subId = triggerInfo.controlsId || triggerInfo.element.getAttribute('aria-controls') || '';
    const checkSubNodes = () => {
      if (subId) {
        const subMenu = doc.getElementById(subId);
        if (subMenu && isScopeVisible(subMenu)) {
          const scoped = queryPaneMenuNodes(subMenu, picker);
          if (scoped.length > 0) return scoped;
        }
        return null;
      }
      const allNow = queryOpenOverlayMenuNodes(doc, picker);
      const fresh = allNow.filter((n) => !beforeSet.has(n) && !n.getAttribute('data-mode-id'));
      if (fresh.length > 0) return fresh;
      const replaced = allNow.filter((n) => {
        if (beforeSet.has(n) || n.getAttribute('data-mode-id')) return false;
        const lines = readOverlayLines(n);
        return lines.length > 0 && THINKING_OPTION_RE.test(lines[0]);
      });
      return replaced.length > 0 ? replaced : null;
    };

    let subNodes = checkSubNodes();
    if (!subNodes) {
      hoverSubmenuTrigger(triggerInfo.element);
      subNodes = await waitFor(checkSubNodes, 700, 60);
    }
    if (!subNodes) {
      try { triggerInfo.element.click(); } catch { dispatchClickSequence(triggerInfo.element); }
      subNodes = await waitFor(checkSubNodes, 800, 60);
    }

    const levels = [];
    const seen = new Set();
    for (const node of (subNodes || [])) {
      const parsed = parseThinkingMenuItem(node, triggerInfo.currentValue || '');
      if (!parsed || seen.has(parsed.name)) continue;
      seen.add(parsed.name);
      levels.push(parsed);
    }
    const selected = levels.find((l) => l.selected);
    return {
      currentThinkingLevel: selected ? selected.name : (triggerInfo.currentValue || ''),
      thinkingLevels: levels,
    };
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

  async function openOverlayForButton(trigger, validateFn) {
    if (!trigger) return null;
    const beforePanes = new Set(Array.from(document.querySelectorAll('gem-menu, .cdk-overlay-container .cdk-overlay-pane')));
    const beforeNodes = new Set(queryModelMenuNodes(document, trigger));

    const findNewPaneOrNodes = () => {
      const ctrlId = trigger.getAttribute('aria-controls');
      if (ctrlId) {
        const controlled = document.getElementById(ctrlId);
        if (controlled && isScopeVisible(controlled) && !isPeriodicOrDialogScope(controlled)) {
          const items = queryPaneMenuNodes(controlled, trigger);
          if (items.length > 0 && (!validateFn || validateFn(items, controlled))) return { pane: controlled, items };
        }
      }
      const panes = Array.from(document.querySelectorAll('gem-menu, .cdk-overlay-container .cdk-overlay-pane'))
        .filter((p) => isScopeVisible(p) && !isPeriodicOrDialogScope(p));
      for (let i = panes.length - 1; i >= 0; i--) {
        if (!beforePanes.has(panes[i])) {
          const items = queryPaneMenuNodes(panes[i], trigger);
          if (items.length > 0 && (!validateFn || validateFn(items, panes[i]))) return { pane: panes[i], items };
        }
      }
      const freshNodes = queryModelMenuNodes(document, trigger).filter((n) => !beforeNodes.has(n));
      if (freshNodes.length > 0 && (!validateFn || validateFn(freshNodes, null))) {
        return { pane: freshNodes[0].closest('gem-menu, .cdk-overlay-pane') || null, items: freshNodes };
      }
      return null;
    };

    const existingOpen = findNewPaneOrNodes();
    if (existingOpen) return existingOpen;

    // Gemini's <gem-popover> tears down and remounts <gem-menu> across model switches, so the first
    // click may only clear a stale aria-expanded="true" (aria-controls=null) before a fresh click opens it.
    for (let attempt = 0; attempt < 3; attempt++) {
      try { trigger.click(); } catch { dispatchClickSequence(trigger); }
      const opened = await waitFor(findNewPaneOrNodes, attempt === 0 ? 700 : 850, 45);
      if (opened) return opened;
      const exp = trigger.getAttribute('aria-expanded');
      if (exp === 'true' && !trigger.getAttribute('aria-controls')) {
        await new Promise((r) => setTimeout(r, 40));
        continue;
      }
      if (exp === 'false') {
        await new Promise((r) => setTimeout(r, 40));
        continue;
      }
      break;
    }

    // Never click inner spans when the button carries Gemini's periodicTableTrigger directive.
    if (!trigger.hasAttribute('periodictabletrigger') && !trigger.hasAttribute('gemmenutrigger')) {
      const inner = trigger.querySelector('.mdc-button__label, [aria-haspopup], span, div');
      if (inner && inner !== trigger) {
        try { inner.click(); } catch { dispatchClickSequence(inner); }
        const opened = await waitFor(findNewPaneOrNodes, 900, 60);
        if (opened) return opened;
      }
    }
    return null;
  }

  async function openModelMenu(picker) {
    if (!picker) return null;
    const existing = findModelOverlayPane(document, picker);
    if (existing) return existing;
    const opened = await openOverlayForButton(picker, (items, pane) => {
      if (pane && isPeriodicOrDialogScope(pane)) return false;
      const hasSemanticModel = items.some((node) => Boolean(
        node.tagName?.toUpperCase() === 'GEM-MENU-ITEM' ||
        node.hasAttribute('data-mode-id') ||
        node.classList?.contains('bard-mode-list-button') ||
        extractThinkingTriggerInfo(node)
      ));
      if (hasSemanticModel) return true;
      return items.some((node) => {
        const parsed = parseModelMenuItem(node, '');
        return Boolean(parsed && (/自动|auto|hydrogen|neon|carbon|flash|pro/i.test(parsed.name)));
      });
    });
    return opened ? opened.pane : null;
  }

  async function closeModelMenu(picker) {
    const isMenuStillOpen = () => {
      if (queryOpenOverlayMenuNodes(document, picker).length > 0) return true;
      return Boolean(picker && picker.getAttribute('aria-expanded') === 'true');
    };
    const dispatchEscapeEverywhere = () => {
      const targets = [];
      if (document.activeElement) targets.push(document.activeElement);
      for (const el of document.querySelectorAll('gem-menu, .cdk-overlay-container .cdk-overlay-pane')) {
        targets.push(el);
      }
      targets.push(document.body, document);
      for (const t of targets) {
        if (!t || typeof t.dispatchEvent !== 'function') continue;
        try {
          t.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', code: 'Escape', keyCode: 27, bubbles: true, cancelable: true }));
        } catch {}
      }
    };

    if (!isMenuStillOpen()) return;
    dispatchEscapeEverywhere();
    let closed = await waitFor(() => !isMenuStillOpen(), 300, 40);
    if (closed) return;

    const backdrop = document.querySelector('.cdk-overlay-backdrop');
    if (backdrop && typeof backdrop.click === 'function') {
      backdrop.click();
      closed = await waitFor(() => !isMenuStillOpen(), 300, 40);
      if (closed) return;
    }

    if (picker && isMenuStillOpen()) {
      try { picker.click(); } catch {}
      closed = await waitFor(() => !isMenuStillOpen(), 700, 40);
      if (closed) {
        await new Promise((resolve) => setTimeout(resolve, 60));
        return;
      }
    }

    // Final outside-click fallback for overlay menus without backdrop (hasBackdrop: false).
    if (isMenuStillOpen() && document.body) {
      try {
        document.body.dispatchEvent(new MouseEvent('mousedown', { bubbles: true, cancelable: true }));
        document.body.dispatchEvent(new MouseEvent('mouseup', { bubbles: true, cancelable: true }));
        document.body.click();
      } catch {}
      await waitFor(() => !isMenuStillOpen(), 500, 40);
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

  function latestUserQuery() {
    const queries = document.querySelectorAll('user-query, [data-test-id="user-query"], ms-chat-turn[data-turn-role="User"]');
    return queries[queries.length - 1];
  }

  function isSubmittedCheck({ baseline, baselineCount, userQuery }) {
    const latestQuery = latestUserQuery();
    if (latestQuery && latestQuery !== userQuery) return true;
    if (isGenerating()) return true;
    if (countReplies() > baselineCount) return true;
    const latest = findLatestReply();
    if (latest && latest !== baseline) return true;
    return false;
  }

  let activeWatch = null;
  let pendingSubmission = null;
  let composingInput = null;
  let lastStateKey = '';
  let cachedCurrentThinkingLevel = '';
  let cachedWebTools = [];

  function collectPlusMenuCheckboxTools(nodes) {
    const list = [];
    const seen = new Set();
    for (const el of nodes || []) {
      if (el.getAttribute('role') !== 'menuitemcheckbox') continue;
      const name = readOverlayLines(el)[0] || readElementLabelText(el);
      if (!name || seen.has(name)) continue;
      seen.add(name);
      list.push({ name, active: el.getAttribute('aria-checked') === 'true', element: el });
    }
    return list;
  }

  const QUOTA_WARNING_RE = /\b\d+\s+(?:prompts?|messages?|requests?)\s+(?:remaining|left)\b|还可以发送\s*\d+|剩余\s*\d+\s*(?:条|次)|(?:接近|即将达到).{0,20}(?:上限|限额)/i;
  const QUOTA_HARD_LIMIT_RE = /(?:已达到|已达|已超过|超出).{0,30}(?:上限|限额|配额)|(?:额度|配额|限额).{0,12}(?:用尽|耗尽|已满|已用完)|\b(?:reached|exceeded)\s+(?:(?:your|the|a|usage|message|prompt|rate|daily|hourly|current)\s+)*limit\b|\b(?:limit|quota)\s+(?:has\s+been\s+)?(?:exceeded|reached|exhausted)\b|\btoo\s+many\s+requests\b/i;
  const UPSELL_TEXT_RE = /(?:升级|upgrade|试用|try\s+google|解锁|unlock|免费试用|subscribe|订阅)/i;

  function detectQuotaAndPlan(doc = document) {
    let plan = '';
    let hasUpsellPrompt = false;
    const planNodes = doc.querySelectorAll(
      "[data-test-id*='plan'], [data-test-id*='tier'], [class*='upsell'], [class*='subscription'], [class*='badge'], [aria-label*='Google AI'], bard-mode-switcher, header"
    );
    for (const node of planNodes) {
      const txt = `${node.getAttribute('aria-label') || ''} ${node.innerText || node.textContent || ''}`.trim();
      if (!txt) continue;
      const isUpsell = Boolean(node.closest("[class*='upsell'], a[href*='subscriptions'], a[href*='upgrade']")) || UPSELL_TEXT_RE.test(txt);
      if (isUpsell) {
        if (/google ai|pro|ultra|advanced|升级|upgrade/i.test(txt)) {
          hasUpsellPrompt = true;
        }
        continue;
      }
      if (/google ai ultra|\bultra\b/i.test(txt)) { plan = 'Google AI Ultra'; break; }
      if (/google ai pro|gemini advanced|\badvanced\b|\bpro\b/i.test(txt)) { plan = 'Google AI Pro'; }
      else if (/workspace/i.test(txt) && !plan) { plan = 'Google Workspace'; }
    }
    if (!plan) {
      const picker = findModelPickerButton(doc);
      const pTxt = picker ? readElementLabelText(picker) : '';
      if (/ultra/i.test(pTxt)) plan = 'Google AI Ultra';
      else if (hasUpsellPrompt) plan = 'Gemini 标准版';
      else if (/neon\s*高|carbon|\bpro\b|进阶/i.test(pTxt)) plan = 'Pro / 高级模型已启用';
      else if (pTxt) plan = 'Gemini 标准版';
    }

    let status = 'ok';
    let notice = '';
    let resetAt = '';
    const bannerNodes = doc.querySelectorAll(
      "[role='alert'], mat-snack-bar-container, simple-snack-bar, mat-dialog-container, .cdk-overlay-container [role='dialog'], [class*='quota'], [class*='limit'], [class*='rate-limit'], [data-test-id*='banner'], [data-test-id*='quota'], [data-test-id*='limit'], input-container [class*='disclaimer'], input-container [class*='footer'], input-container [class*='notice'], .input-area-container [class*='notice']"
    );
    for (const banner of bannerNodes) {
      if (!isElementVisible(banner)) continue;
      const txt = normalizeModelLabel(banner.innerText || banner.textContent);
      if (!txt || txt.length > 600) continue;
      if (QUOTA_HARD_LIMIT_RE.test(txt) || QUOTA_WARNING_RE.test(txt)) {
        status = QUOTA_HARD_LIMIT_RE.test(txt) ? 'limited' : 'warning';
        notice = txt.slice(0, 180);
        const timeMatch = txt.match(/(\d{1,2}:\d{2}(?:\s?[AP]M)?|\d+\s?(?:小时|分钟|hours?|minutes?))/i);
        resetAt = timeMatch ? timeMatch[0] : '';
        if (status === 'limited') break;
      }
    }
    return { plan, status, notice, resetAt };
  }

  function findComposer(doc = document) {
    const input = findInput(doc);
    return input?.closest('input-container') || input?.closest('.input-area-container') || input?.closest('.input-area');
  }

  function findAttachmentPreviewNodes(doc = document) {
    const composer = findComposer(doc);
    if (!composer) return [];
    const selectors = [
      'uploader-file-preview',
      "[data-test-id*='file-preview']",
      "[data-test-id*='image-preview']",
      'file-preview-chip',
      '.file-preview-container [class*="name"]',
      '.attachment-chip',
    ];
    const matched = [];
    const seen = new Set();
    for (const sel of selectors) {
      let nodes = [];
      try { nodes = composer.querySelectorAll(sel); } catch { continue; }
      for (const el of nodes) {
        if (seen.has(el) || !isElementVisible(el)) continue;
        seen.add(el);
        matched.push(el);
      }
    }
    return matched.filter((el) => !matched.some((other) => other !== el && other.contains(el)));
  }

  function readAttachmentLabel(el, imageIndex) {
    if (!el) return '';
    const clone = el.cloneNode(true);
    clone.querySelectorAll('button, [role="button"], mat-icon, .mat-icon, svg').forEach((n) => n.remove());
    const textLabel = normalizeModelLabel(clone.innerText || clone.textContent || '');
    if (textLabel && !/^(移除|删除|remove|delete|close|关闭)$/i.test(textLabel)) {
      return textLabel;
    }
    const img = el.querySelector('img');
    const candidates = [
      img ? img.getAttribute('alt') : '',
      img ? img.getAttribute('title') : '',
      el.getAttribute('title'),
      el.getAttribute('aria-label'),
    ];
    for (const raw of candidates) {
      const cleaned = normalizeModelLabel(String(raw || '').replace(/^(?:移除|删除|remove|delete|preview|预览)\s*[:：\-]?\s*/i, ''));
      if (cleaned && !/^(移除|删除|remove|delete|image|图片|preview|预览)$/i.test(cleaned)) {
        return cleaned;
      }
    }
    if (img || /image|img/i.test(el.getAttribute('data-test-id') || '')) {
      return `图片附件 ${imageIndex}`;
    }
    return '';
  }

  function readAttachmentLabels(nodes) {
    const files = [];
    let imgCount = 0;
    for (const el of nodes) {
      if (el.querySelector('img') || /image|img/i.test(el.getAttribute('data-test-id') || '')) {
        imgCount++;
      }
      files.push(readAttachmentLabel(el, imgCount || (files.length + 1)) || ('文件附件 ' + (files.length + 1)));
    }
    return files;
  }

  function listAttachmentsFromDOM(doc = document) {
    return readAttachmentLabels(findAttachmentPreviewNodes(doc));
  }

  function getUploadStatus(doc = document) {
    const nodes = findAttachmentPreviewNodes(doc);
    const files = readAttachmentLabels(nodes);
    const uploader = findComposer(doc)?.querySelector('uploader, .file-preview-container');
    const progressSelectors = ['mat-progress-spinner', 'mat-progress-bar', '[role="progressbar"]', '[aria-busy="true"]', '.uploading', '.loading'];
    let uploading = Boolean(uploader && firstVisibleMatch(uploader, progressSelectors));
    let brokenImages = 0;
    for (const el of nodes) {
      if (firstVisibleMatch(el, progressSelectors)) {
        uploading = true;
      }
      const imgs = el.querySelectorAll('img[src]');
      for (const img of imgs) {
        if (!isElementVisible(img)) continue;
        if (!img.complete) {
          uploading = true;
        } else if (img.naturalWidth === 0) {
          brokenImages++;
        }
      }
    }
    return {
      ok: true,
      files,
      count: Math.max(nodes.length, files.length),
      uploading,
      brokenImages,
    };
  }

  function findWebToolButtons(doc = document) {
    const knownRe = /(deep research|深度研究|canvas|画布|create image|生成图片|制作图片|制作视频|制作音乐|在 google 上搜索|google search|学习辅导|guided learning|引导式学习)/i;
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

  function findPlusMenuButton(doc = document) {
    return firstVisibleMatch(doc, [
      "button[aria-label*='上传和工具' i]",
      "button[aria-label*='Upload and tools' i]",
      'uploader button',
      'button.upload-card-button',
      "button[aria-label*='Add files' i]",
      "button[aria-label*='添加文件' i]",
      "button[aria-label*='Upload' i]",
      "button[aria-label*='上传' i]",
      ".input-area button:has(mat-icon[fonticon='add'])",
      ".input-area button:has(mat-icon[fonticon='add_circle'])",
    ]);
  }

  function queryVisibleGemMenuItems(doc = document) {
    const nodes = Array.from(doc.querySelectorAll("gem-menu gem-menu-item, .cdk-overlay-container [role='menuitem'], .cdk-overlay-container [role='menuitemcheckbox'], .cdk-overlay-container [role='menuitemradio'], .cdk-overlay-container button.mat-mdc-menu-item"));
    const visible = [];
    const seen = new Set();
    for (const n of nodes) {
      if (seen.has(n) || !isOverlayItemRenderable(n)) continue;
      seen.add(n);
      visible.push(n);
    }
    return visible.filter((node) => !visible.some((other) => other !== node && node.contains(other)));
  }

  function hoverSubmenuTrigger(el) {
    if (!el) return;
    for (const type of ['mouseenter', 'mouseover']) {
      try { el.dispatchEvent(new MouseEvent(type, { bubbles: true, cancelable: true })); } catch {}
    }
    for (const type of ['pointerenter', 'pointerover']) {
      try { el.dispatchEvent(new PointerEvent(type, { bubbles: true, cancelable: true })); } catch {}
    }
  }

  async function openPlusMenu(doc = document) {
    const plusBtn = findPlusMenuButton(doc);
    if (!plusBtn) return null;
    if (plusBtn.getAttribute('aria-expanded') === 'true') {
      const existing = queryVisibleGemMenuItems(doc);
      if (existing.length > 0) return { trigger: plusBtn, items: existing };
    }
    try { plusBtn.click(); } catch { dispatchClickSequence(plusBtn); }
    const items = await waitFor(() => {
      const found = queryVisibleGemMenuItems(doc);
      return found.length > 0 ? found : null;
    }, 1200, 60);
    return items ? { trigger: plusBtn, items } : null;
  }

  async function expandMoreSubmenu(triggerRe, targetMatchRe, doc = document) {
    const items = queryVisibleGemMenuItems(doc);
    const triggerItem = items.find((i) => triggerRe.test(readOverlayLines(i).join(' ')));
    if (!triggerItem) return null;
    const beforeSet = new Set(items);
    hoverSubmenuTrigger(triggerItem);
    let subItems = await waitFor(() => {
      const now = queryVisibleGemMenuItems(doc);
      const fresh = now.filter((n) => !beforeSet.has(n));
      if (targetMatchRe) {
        const hit = fresh.find((n) => targetMatchRe.test(readOverlayLines(n).join(' ')));
        if (hit) return fresh;
      }
      return fresh.length > 0 ? fresh : null;
    }, 650, 60);
    if (!subItems) {
      try { triggerItem.click(); } catch { dispatchClickSequence(triggerItem); }
      subItems = await waitFor(() => {
        const now = queryVisibleGemMenuItems(doc);
        const fresh = now.filter((n) => !beforeSet.has(n));
        return fresh.length > 0 ? fresh : null;
      }, 650, 60);
    }
    return subItems || [];
  }

  async function openImportCodeDialog(doc = document) {
    const opened = await openPlusMenu(doc);
    if (!opened) return null;
    const impMatchRe = /^(?:导入代码|import code|上传代码)/i;
    let impItem = opened.items.find((i) => impMatchRe.test(readOverlayLines(i).join(' ')));
    if (!impItem) {
      const subItems = await expandMoreSubmenu(/更多上传选项|more upload/i, impMatchRe, doc);
      if (subItems) {
        impItem = subItems.find((i) => impMatchRe.test(readOverlayLines(i).join(' ')));
      }
    }
    if (!impItem) {
      await closeModelMenu(opened.trigger);
      return null;
    }
    try { impItem.click(); } catch { dispatchClickSequence(impItem); }
    const dialog = await waitFor(() => {
      const dlg = doc.querySelector('mat-dialog-container, [role="dialog"]');
      return dlg && isElementVisible(dlg) ? dlg : null;
    }, 1800, 60);
    return dialog;
  }

  function splitPickerModelAndThinking(rawLabel) {
    const label = normalizeModelLabel(rawLabel);
    if (!label || GENERIC_BRAND_RE.test(label)) return { model: '', thinking: '' };
    const m = label.match(/^(.+?)\s+(自动|低|中|高|low|medium|high)$/i);
    if (m && m[1] && !GENERIC_BRAND_RE.test(m[1])) {
      return { model: m[1].trim(), thinking: m[2].trim() };
    }
    return { model: label, thinking: '' };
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
    const pickerLabel = picker ? readElementLabelText(picker) : '';
    const parsedPicker = splitPickerModelAndThinking(pickerLabel);
    const currentModel = parsedPicker.model;
    const currentThinkingLevel = parsedPicker.thinking || cachedCurrentThinkingLevel;
    const quota = next === 'ready' ? detectQuotaAndPlan() : { plan: '', status: 'unknown', notice: '', resetAt: '' };
    const stateKey = JSON.stringify([next, location.href, account.email, currentModel, currentThinkingLevel, quota]);
    if (force || stateKey !== lastStateKey) {
      lastStateKey = stateKey;
      emit({
        type: 'state',
        state: next,
        url: location.href,
        accountEmail: account.email,
        currentModel,
        currentThinkingLevel,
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

    const generating = isGenerating();
    const liveQuota = detectQuotaAndPlan();
    const reply = findLatestReply();

    if (!reply || reply === activeWatch.baseline) {
      if (!generating && liveQuota.status === 'limited' && Date.now() - activeWatch.startedAt >= 1200) {
        const turnId = activeWatch.turnId;
        activeWatch.settled = true;
        activeWatch = null;
        emit({
          type: 'error',
          turnId,
          quotaLimited: true,
          message: liveQuota.notice || '检测到 Gemini 额度已达上限，已自动中断',
          url: location.href,
        });
      }
      return;
    }

    if (activeWatch.reply && activeWatch.reply !== reply) {
      activeWatch.lastText = '';
      activeWatch.lastThought = '';
      activeWatch.lastChange = Date.now();
    }
    activeWatch.reply = reply;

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
    if (!generating && liveQuota.status === 'limited' && silentFor >= 700 && !text.includes('webegg_')) {
      const turnId = activeWatch.turnId;
      activeWatch.settled = true;
      activeWatch = null;
      emit({
        type: 'error',
        turnId,
        quotaLimited: true,
        message: liveQuota.notice || text || '检测到 Gemini 额度已达上限，已自动中断',
        url: location.href,
      });
      return;
    }
    if (!generating && (text || options.length > 0) && silentFor >= 900) {
      const turnId = activeWatch.turnId;
      activeWatch.settled = true;
      activeWatch = null;
      emit({ type: 'done', turnId, text, thought, options, quotaLimited: liveQuota.status === 'limited', url: location.href });
    }
  }

  const observer = new MutationObserver(() => {
    tickWatch();
  });
  observer.observe(document, { childList: true, subtree: true, characterData: true });
  const timer = setInterval(tickWatch, 200);
  const onCompositionStart = (event) => { composingInput = event.target; };
  const onCompositionEnd = () => { composingInput = null; };
  document.addEventListener('compositionstart', onCompositionStart, true);
  document.addEventListener('compositionend', onCompositionEnd, true);

  globalThis.__webeggBridge = {
    getMetadata() {
      const account = detectAccountInfo();
      const picker = findModelPickerButton();
      const pickerLabel = picker ? readElementLabelText(picker) : '';
      const parsedPicker = splitPickerModelAndThinking(pickerLabel);
      const currentModel = parsedPicker.model;
      const quota = detectQuotaAndPlan();
      const attachments = listAttachmentsFromDOM();
      const inlineTools = findWebToolButtons().map((t) => ({ name: t.name, active: t.active }));
      const webTools = inlineTools.length > 0 ? inlineTools : cachedWebTools;
      return {
        url: location.href,
        accountEmail: account.email,
        currentModel,
        currentThinkingLevel: parsedPicker.thinking || cachedCurrentThinkingLevel,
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
      if (preferCodeImport) {
        const dlg = await openImportCodeDialog(document);
        if (dlg) {
          const folderBtn = Array.from(dlg.querySelectorAll('button')).find((b) =>
            isElementVisible(b) && /上传文件夹|upload folder/i.test(readElementLabelText(b))
          );
          if (folderBtn) {
            try { folderBtn.click(); } catch { dispatchClickSequence(folderBtn); }
            return { ok: true, clicked: true, nativeImportCode: true };
          }
        }
      }
      const opened = await openPlusMenu(document);
      if (opened) {
        const items = opened.items.filter((item) => !item.disabled && item.getAttribute('aria-disabled') !== 'true');
        const labelOf = (node) => readOverlayLines(node).join(' ');
        const matched = items.find((i) => /^(?:上传文件|从设备上传|upload files?|upload from (?:computer|device))/i.test(labelOf(i))) ||
          items.find((i) => /上传文件|upload file/i.test(labelOf(i)));
        if (matched) {
          try { matched.click(); } catch { dispatchClickSequence(matched); }
          return { ok: true, clicked: true };
        }
        await closeModelMenu(opened.trigger);
      }
      const quickUpload = firstVisibleMatch(document, ["[data-test-id='local-images-files-uploader-button']"]);
      if (quickUpload) {
        try { quickUpload.click(); } catch { dispatchClickSequence(quickUpload); }
        return { ok: true, clicked: true };
      }
      const fileInput = findComposer()?.querySelector("input[type='file']");
      if (fileInput) {
        fileInput.click();
        return { ok: true, clicked: true };
      }
      return { ok: false, clicked: false };
    },

    async importCodeFromGitHub(repoUrl) {
      const urlText = String(repoUrl || '').trim();
      if (!urlText) return { ok: false, error: 'GitHub 代码库网址不能为空' };
      const dlg = await openImportCodeDialog(document);
      if (!dlg) {
        return { ok: false, error: '未能在 Gemini 中打开「导入代码」对话框' };
      }
      const input = dlg.querySelector('input[type="text"], input[type="url"], input:not([type="file"]):not([type="hidden"]), textarea');
      if (!input) {
        await closeModelMenu(null);
        return { ok: false, error: '未找到 GitHub 代码库输入框' };
      }
      setInputFallback(input, urlText);
      const importBtn = await waitFor(() => {
        const btns = Array.from(dlg.querySelectorAll('button')).filter((b) => isElementVisible(b));
        const cand = btns.find((b) => /^(?:导入|import)$/i.test(readElementLabelText(b)));
        return cand && !cand.disabled && cand.getAttribute('aria-disabled') !== 'true' ? cand : null;
      }, 1500, 60);
      if (!importBtn) {
        await closeModelMenu(null);
        return { ok: false, error: 'GitHub 代码库网址无效或「导入」按钮不可用' };
      }
      try { importBtn.click(); } catch { dispatchClickSequence(importBtn); }
      const settled = await waitFor(() => {
        const stillOpen = document.querySelector('mat-dialog-container, [role="dialog"]');
        if (!stillOpen || !isElementVisible(stillOpen)) return { closed: true };
        const errEl = stillOpen.querySelector('[role="alert"], mat-error, .error, [class*="error"]');
        const errTxt = errEl && isElementVisible(errEl) ? readElementLabelText(errEl) : '';
        if (errTxt) return { error: errTxt };
        return null;
      }, 10000, 120);
      if (settled && settled.error) {
        await closeModelMenu(null);
        return { ok: false, error: settled.error };
      }
      if (!settled) {
        return { ok: false, error: '导入 GitHub 代码库超时，请检查 Gemini 窗口状态' };
      }
      const status = await waitFor(() => {
        const st = getUploadStatus(document);
        return st.count > 0 && !st.uploading ? st : null;
      }, 5000, 150);
      return {
        ok: true,
        files: status ? status.files : listAttachmentsFromDOM(),
      };
    },

    listAttachments() {
      return { ok: true, files: listAttachmentsFromDOM() };
    },

    getUploadStatus() {
      return getUploadStatus();
    },

    async clearAttachments() {
      let cleared = 0;
      for (const preview of findAttachmentPreviewNodes()) {
        const buttons = Array.from(preview.querySelectorAll('button')).filter(isElementVisible);
        const btn = buttons.find((item) => /移除|删除|remove|delete|close/i.test(
          (item.getAttribute('aria-label') || '') + ' ' + (item.getAttribute('title') || '') + ' ' + item.textContent
        )) || (buttons.length === 1 ? buttons[0] : null);
        if (!btn) continue;
        btn.click();
        cleared++;
      }
      const empty = await waitFor(() => findAttachmentPreviewNodes().length === 0, 1200, 80);
      return { ok: Boolean(empty), cleared };
    },

    async listWebTools() {
      const opened = await openPlusMenu(document);
      if (!opened) {
        const inline = findWebToolButtons().map((t) => ({ name: t.name, active: t.active }));
        if (inline.length > 0) cachedWebTools = inline;
        return { ok: true, tools: inline.length > 0 ? inline : cachedWebTools };
      }
      const subItems = await expandMoreSubmenu(/更多工具|more tools/i, null, document);
      const combined = collectPlusMenuCheckboxTools([...opened.items, ...(subItems || [])]);
      await closeModelMenu(opened.trigger);
      const result = combined.map((t) => ({ name: t.name, active: t.active }));
      if (result.length > 0) cachedWebTools = result;
      return { ok: true, tools: result };
    },

    async toggleWebTool(targetName) {
      const wanted = String(targetName || '').trim().toLowerCase();
      const opened = await openPlusMenu(document);
      if (opened) {
        const subItems = await expandMoreSubmenu(/更多工具|more tools/i, null, document);
        const tools = collectPlusMenuCheckboxTools([...opened.items, ...(subItems || [])]);
        const match = tools.find((t) => t.name.toLowerCase() === wanted || t.name.toLowerCase().includes(wanted));
        if (match) {
          const expectedActive = !match.active;
          try { match.element.click(); } catch { dispatchClickSequence(match.element); }
          await new Promise((r) => setTimeout(r, 200));
          const updated = tools.map((t) => ({
            name: t.name,
            active: t.name === match.name ? expectedActive : t.active,
          }));
          if (updated.length > 0) cachedWebTools = updated;
          await closeModelMenu(opened.trigger);
          return { ok: true, tools: updated };
        }
        await closeModelMenu(opened.trigger);
      }

      const inlineMatch = findWebToolButtons().find((t) => t.name.toLowerCase() === wanted || t.name.toLowerCase().includes(wanted));
      if (!inlineMatch) {
        return { ok: false, error: `未找到 Gemini 网页工具「${targetName}」` };
      }
      dispatchClickSequence(inlineMatch.element);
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
        return { ok: false, error: '未找到 Gemini 模型切换按钮', models: [], thinkingLevels: [] };
      }
      const rawCurrent = readElementLabelText(picker);
      let activePane = findModelOverlayPane(document, picker);
      const wasOpen = Boolean(activePane);
      if (!wasOpen) {
        activePane = await openModelMenu(picker);
      }
      if (!activePane) {
        return {
          ok: false,
          currentModel: GENERIC_BRAND_RE.test(rawCurrent) ? '' : rawCurrent,
          error: '未能打开 Gemini 模型菜单，请检查页面窗口状态',
          models: [],
          thinkingLevels: [],
        };
      }
      const parsedMenu = readMenuContent(document, picker, rawCurrent, activePane);
      const models = parsedMenu.models.map((item) => ({
        name: item.name,
        description: item.description,
        selected: item.selected,
        disabled: item.disabled,
        disabledReason: item.disabledReason,
      }));
      let currentThinkingLevel = '';
      let thinkingLevels = [];

      if (parsedMenu.inlineThinking.length > 0) {
        thinkingLevels = parsedMenu.inlineThinking.map((item) => ({
          name: item.name,
          description: item.description,
          selected: item.selected,
        }));
        const selectedT = thinkingLevels.find((t) => t.selected);
        currentThinkingLevel = selectedT ? selectedT.name : '';
      } else if (parsedMenu.thinkingTrigger) {
        const sub = await readThinkingSubmenu(parsedMenu.thinkingTrigger, parsedMenu.nodes, document, picker);
        currentThinkingLevel = sub.currentThinkingLevel;
        thinkingLevels = sub.thinkingLevels.map((item) => ({
          name: item.name,
          description: item.description,
          selected: item.selected,
        }));
      }

      if (!wasOpen) {
        await closeModelMenu(picker);
      }

      if (thinkingLevels.length === 0) {
        const standalone = findStandaloneThinkingButton(document, picker);
        if (standalone) {
          const openedSub = await openOverlayForButton(standalone, (items) => items.length > 0);
          if (openedSub) {
            const parsedLevels = openedSub.items.map((n) => parseThinkingMenuItem(n, '')).filter(Boolean);
            thinkingLevels = parsedLevels.map((item) => ({
              name: item.name,
              description: item.description,
              selected: item.selected,
            }));
            const selectedT = thinkingLevels.find((t) => t.selected);
            currentThinkingLevel = selectedT ? selectedT.name : readElementLabelText(standalone);
            await closeModelMenu(standalone);
          }
        }
      }

      if (currentThinkingLevel) {
        cachedCurrentThinkingLevel = currentThinkingLevel;
      } else if (thinkingLevels.length === 0) {
        cachedCurrentThinkingLevel = '';
      }

      const selectedModel = models.find((m) => m.selected);
      const current = selectedModel
        ? selectedModel.name
        : (GENERIC_BRAND_RE.test(rawCurrent) ? '' : rawCurrent);

      return {
        ok: models.length > 0,
        currentModel: current,
        models,
        currentThinkingLevel,
        thinkingLevels,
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
      if (!GENERIC_BRAND_RE.test(currentBefore) && currentBefore.toLowerCase() === wanted) {
        reportState(true);
        return { ok: true, currentModel: currentBefore };
      }

      const activePane = await openModelMenu(picker);
      if (!activePane) {
        return { ok: false, error: '未能打开模型选择菜单' };
      }
      const parsedMenu = readMenuContent(document, picker, currentBefore, activePane);
      const parsedItems = parsedMenu.models;
      let targetParsed = null;

      for (const parsed of parsedItems) {
        const nameLower = parsed.name.toLowerCase();
        const descLower = (parsed.description || '').toLowerCase();
        const fullLower = `${parsed.name} ${parsed.description}`.trim().toLowerCase();
        if (nameLower === wanted || descLower === wanted || fullLower === wanted) {
          targetParsed = parsed;
          break;
        }
      }
      if (!targetParsed) {
        for (const parsed of parsedItems) {
          const nameLower = parsed.name.toLowerCase();
          const fullLower = `${parsed.name} ${parsed.description}`.trim().toLowerCase();
          if (nameLower.includes(wanted) || fullLower.includes(wanted) || wanted.includes(nameLower)) {
            targetParsed = parsed;
            break;
          }
        }
      }

      const serializeModels = (selectedName = '') => parsedItems.map((item) => ({
        name: item.name,
        description: item.description,
        selected: selectedName ? item.name.toLowerCase() === selectedName.toLowerCase() : item.selected,
        disabled: item.disabled,
        disabledReason: item.disabledReason,
      }));

      if (!targetParsed) {
        await closeModelMenu(picker);
        return { ok: false, error: `未找到模型「${targetName}」`, models: serializeModels() };
      }
      if (targetParsed.disabled) {
        await closeModelMenu(picker);
        const suffix = targetParsed.disabledReason ? `（${targetParsed.disabledReason}）` : '';
        return { ok: false, error: `模型「${targetParsed.name}」当前不可用${suffix}`, models: serializeModels() };
      }

      const targetEl = targetParsed.element;
      const targetModelName = targetParsed.name;
      const targetLabels = [targetModelName, targetParsed.description, targetModelName + ' ' + targetParsed.description, targetParsed.description + ' ' + targetModelName]
        .map((label) => normalizeModelLabel(label).toLowerCase()).filter(Boolean);
      const matchesTarget = (label) => {
        const norm = normalizeModelLabel(label).toLowerCase();
        if (!norm || GENERIC_BRAND_RE.test(norm)) return false;
        return targetLabels.some((t) => norm === t || t.includes(norm) || norm.includes(t));
      };
      if (targetParsed.selected) {
        await closeModelMenu(picker);
        return { ok: true, currentModel: targetModelName, models: serializeModels(targetModelName) };
      }
      try {
        targetEl.click();
      } catch {
        dispatchClickSequence(targetEl);
      }

      let confirmed = await waitFor(() => {
        const latest = findModelPickerButton() || picker;
        const now = readElementLabelText(latest);
        return matchesTarget(now) || (isOverlayItemRenderable(targetEl) && hasSelectedState(targetEl));
      }, 1500, 80);
      if (!confirmed) {
        const latestPicker = findModelPickerButton() || picker;
        const pane = findModelOverlayPane(document, latestPicker) || await openModelMenu(latestPicker);
        confirmed = Boolean(pane && readMenuContent(document, latestPicker, '', pane).models
          .some((item) => item.selected && matchesTarget(item.name)));
        if (pane) await closeModelMenu(latestPicker);
      } else if (findModelOverlayPane(document, picker)) {
        await closeModelMenu(picker);
      }
      if (!confirmed) {
        return {
          ok: false,
          error: `模型「${targetModelName}」切换未生效，该模型可能当前不可用或已达上限`,
          models: serializeModels(),
        };
      }

      reportState(true);
      return { ok: true, currentModel: targetModelName, models: serializeModels(targetModelName) };
    },

    async switchThinkingLevel(targetLevel) {
      const wanted = String(targetLevel || '').trim().toLowerCase();
      if (!wanted) return { ok: false, error: '目标思考程度不能为空' };

      const matchOption = (items) => {
        const exact = items.find((item) => item.name.toLowerCase() === wanted);
        if (exact) return exact;
        return items.find((item) => {
          const full = `${item.name} ${item.description}`.trim().toLowerCase();
          return item.name.toLowerCase().includes(wanted) || full.includes(wanted) || wanted.includes(item.name.toLowerCase());
        }) || null;
      };

      const picker = await waitFor(() => findModelPickerButton(), 2500, 80);
      const standalone = findStandaloneThinkingButton(document, picker);
      if (standalone) {
        const opened = await openOverlayForButton(standalone, (items) => items.length > 0);
        if (!opened) return { ok: false, error: '未能打开思考程度菜单' };
        const parsedLevels = opened.items.map((n) => parseThinkingMenuItem(n, '')).filter(Boolean);
        const target = matchOption(parsedLevels);
        if (!target) {
          await closeModelMenu(standalone);
          return { ok: false, error: `未找到思考程度「${targetLevel}」` };
        }
        try { target.element.click(); } catch { dispatchClickSequence(target.element); }
        await new Promise((r) => setTimeout(r, 250));
        await closeModelMenu(standalone);
        cachedCurrentThinkingLevel = target.name;
        const thinkingLevels = parsedLevels.map((item) => ({
          name: item.name,
          description: item.description,
          selected: item.name.toLowerCase() === target.name.toLowerCase(),
        }));
        reportState(true);
        return { ok: true, currentThinkingLevel: target.name, thinkingLevels };
      }

      if (!picker) {
        return { ok: false, error: '未找到 Gemini 模型或思考程度控件' };
      }
      const activePane = await openModelMenu(picker);
      if (!activePane) {
        return { ok: false, error: '未能打开 Gemini 模型选择菜单' };
      }

      const parsedMenu = readMenuContent(document, picker, readElementLabelText(picker), activePane);
      let levels = parsedMenu.inlineThinking;
      if (levels.length === 0 && parsedMenu.thinkingTrigger) {
        const sub = await readThinkingSubmenu(parsedMenu.thinkingTrigger, parsedMenu.nodes, document, picker);
        levels = sub.thinkingLevels;
      }

      if (levels.length === 0) {
        await closeModelMenu(picker);
        return { ok: false, error: '当前模型暂不支持切换思考程度' };
      }

      const target = matchOption(levels);
      if (!target) {
        await closeModelMenu(picker);
        return { ok: false, error: `未找到思考程度「${targetLevel}」` };
      }

      try {
        target.element.click();
      } catch {
        dispatchClickSequence(target.element);
      }
      await waitFor(() => {
        return hasSelectedState(target.element) || !findModelOverlayPane(document, picker);
      }, 900, 60);
      await closeModelMenu(picker);

      cachedCurrentThinkingLevel = target.name;
      const thinkingLevels = levels.map((item) => ({
        name: item.name,
        description: item.description,
        selected: item.name.toLowerCase() === target.name.toLowerCase(),
      }));
      reportState(true);
      return { ok: true, currentThinkingLevel: target.name, thinkingLevels };
    },

    async openConversation(targetUrl) {
      const normTarget = String(targetUrl || '').split('?')[0].split('#')[0].replace(/\/+$/, '');
      if (!normTarget) return { ok: false, error: '目标对话地址为空' };
      const extractThreadId = (urlStr) => {
        const m = String(urlStr || '').match(/\/app\/([^/?#]+)/);
        return m ? m[1] : '';
      };
      const convId = extractThreadId(normTarget);
      const isMatch = (cur) => cur === normTarget;
      const normCur = location.href.split('?')[0].split('#')[0].replace(/\/+$/, '');
      if (isMatch(normCur)) {
        return { ok: true, alreadyActive: true, url: location.href };
      }
      if (convId) {
        const candidates = document.querySelectorAll('a[href*="/app/"]');
        for (const link of candidates) {
          const href = link.href.split('?')[0].split('#')[0].replace(/\/+$/, '');
          if (!isMatch(href) || !isElementVisible(link)) continue;
          dispatchClickSequence(link);
          const switched = await waitFor(() => {
            const cur = location.href.split('?')[0].split('#')[0].replace(/\/+$/, '');
            return isMatch(cur) && Boolean(findInput());
          }, 4500, 100);
          if (switched) {
            reportState(true);
            return { ok: true, clickedSidebar: true, url: location.href };
          }
        }
      }
      return { ok: false, needNavigate: true, url: location.href };
    },

    async prepareInput() {
      const quota = detectQuotaAndPlan();
      if (quota.status === 'limited') {
        return { ok: false, quotaLimited: true, error: quota.notice || '检测到当前 Gemini 账号额度已达上限，已自动中断发送' };
      }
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
      }
      const composer = findComposer() || document;
      await waitFor(() => isSendButtonReady(findSendButton(composer)), 5000, 80);
      return { ok: true };
    },

    prepareSend(turnId, expectedText) {
      const input = findInput();
      if (input && input === composingInput) {
        return { ok: false, error: 'Gemini 输入框正在进行输入法转换，请完成输入后重试' };
      }
      const normalize = (value) => value.replace(/\r\n?/g, '\n').replace(/\u00a0/g, ' ').trimEnd();
      if (!input || normalize(readComposerText(input)) !== normalize(expectedText)) {
        return { ok: false, error: 'Gemini 输入框内容与待发消息不一致，请检查后重试' };
      }
      const quota = detectQuotaAndPlan();
      if (quota.status === 'limited') {
        return { ok: false, quotaLimited: true, error: quota.notice || 'Gemini 已达额度上限' };
      }
      if (isGenerating()) {
        return { ok: false, error: 'Gemini 正在生成回复，请稍后重试' };
      }

      const button = findSendButton(findComposer() || document);
      let target = { method: 'enter' };
      if (button) {
        if (!isSendButtonReady(button)) {
          return { ok: false, error: 'Gemini 发送按钮尚不可用，请检查输入框和附件' };
        }
        button.scrollIntoView({ block: 'nearest', inline: 'nearest', behavior: 'instant' });
        const rect = button.getBoundingClientRect();
        const x = rect.left + rect.width / 2;
        const y = rect.top + rect.height / 2;
        if (!button.contains(document.elementFromPoint(x, y))) {
          return { ok: false, error: 'Gemini 发送按钮被遮挡，请关闭覆盖在输入框上的菜单或弹窗' };
        }
        target = { method: 'click', x, y };
      } else {
        input.focus();
        if (document.activeElement !== input) {
          return { ok: false, error: 'Gemini 输入框无法获得焦点' };
        }
      }

      const baseline = findLatestReply();
      const baselineCount = countReplies();
      pendingSubmission = { baseline, baselineCount, userQuery: latestUserQuery() };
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

      return { ok: true, ...target };
    },

    async verifySubmitted() {
      const submission = pendingSubmission;
      pendingSubmission = null;
      const submitted = submission && await waitFor(() => isSubmittedCheck(submission), 5000, 80);
      if (submitted) {
        return { submitted: true };
      }
      const quota = detectQuotaAndPlan();
      if (quota.status === 'limited') {
        return { submitted: false, quotaLimited: true, error: quota.notice || 'Gemini 已达额度上限' };
      }
      return { submitted: false };
    },

    stopGeneration() {
      activeWatch = null;
      pendingSubmission = null;
      const stopBtn = findStopButton();
      if (stopBtn) {
        try { stopBtn.click(); } catch {}
        dispatchClickSequence(stopBtn);
        return { ok: true, stopped: true };
      }
      const input = findInput();
      if (input && readInputValue(input).trim() !== '') {
        clearInput(input);
      }
      return { ok: true, stopped: false };
    },

    startNewChat() {
      if (/^(?:\/u\/\d+)?\/app\/?$/.test(location.pathname)) {
        return { ok: true, clicked: false, isRootApp: true };
      }
      const button = firstVisibleMatch(document, [
        "[data-test-id='new-chat-button'] a",
        "[data-test-id='new-chat-button'] button",
        "a[aria-label*='New chat' i]",
        "button[aria-label*='New chat' i]",
        "a[aria-label*='新对话' i]",
        "button[aria-label*='新对话' i]",
        "button[aria-label*='发起新对话' i]",
        "button:has(mat-icon[fonticon='edit_square'])",
      ]);
      if (button) {
        button.click();
        return { ok: true, clicked: true, isRootApp: false };
      }
      return { ok: false, clicked: false, isRootApp: false };
    },

    stopWatch() {
      activeWatch = null;
      pendingSubmission = null;
      return { ok: true };
    },

    destroy() {
      activeWatch = null;
      observer.disconnect();
      clearInterval(timer);
      document.removeEventListener('compositionstart', onCompositionStart, true);
      document.removeEventListener('compositionend', onCompositionEnd, true);
    },
  };

  reportState(true);
  return true;
})();
