/* GEO Chat Widget v1
 * 站点 AI 客服悬浮气泡 + 聊天面板,纯 vanilla JS,无外部依赖。
 *
 * 注入方式(由站点 base.html 模板自动添加):
 *   <script src="/widget.js?site=demo&base=https://your.com" defer></script>
 *
 * 协议:
 *   POST /api/v1/public/sites/:slug/chat/init      → { enabled, session_id, agent_name, welcome_message, agent_avatar }
 *   POST /api/v1/public/sites/:slug/chat/send      → SSE stream: data: {type,...}\n\n
 *   POST /api/v1/public/sites/:slug/chat/feedback  → { message_id, value }
 *   POST /api/v1/public/sites/:slug/chat/lead      → { session_id, name, phone, email, message }
 *
 * 安全:
 *   - 所有用户输入做 textContent 渲染(不 innerHTML),挡 XSS
 *   - visitor_id 存 localStorage,UUID v4
 */
(function () {
  'use strict';

  // ─── 配置 ──────────────────────────────────────────────────────────
  var script = document.currentScript || (function () {
    var s = document.getElementsByTagName('script');
    return s[s.length - 1];
  })();
  var url = new URL(script.src, location.href);
  var SITE = url.searchParams.get('site') || '';
  var BASE = url.searchParams.get('base') || location.origin;
  if (!SITE) { console.warn('[geo-chat] missing site param'); return; }

  // visitor_id 持久化
  var VISITOR_KEY = 'geo.chat.visitor';
  function getVisitorID() {
    try {
      var v = localStorage.getItem(VISITOR_KEY);
      if (v) return v;
      v = (crypto && crypto.randomUUID) ? crypto.randomUUID() : ('v-' + Date.now() + '-' + Math.random().toString(36).slice(2));
      localStorage.setItem(VISITOR_KEY, v);
      return v;
    } catch (_) { return 'tmp-' + Date.now(); }
  }

  // ─── 样式 ──────────────────────────────────────────────────────────
  var css = '\n' +
'.gchat-bubble{position:fixed;right:24px;bottom:24px;width:60px;height:60px;border-radius:50%;background:#3b82f6;color:#fff;border:0;cursor:pointer;font-size:28px;box-shadow:0 8px 24px rgba(15,23,42,.16);z-index:2147483646;display:flex;align-items:center;justify-content:center;transition:transform .15s}\n' +
'.gchat-bubble:hover{transform:scale(1.08)}\n' +
'.gchat-panel{position:fixed;right:24px;bottom:96px;width:380px;max-width:calc(100vw - 32px);height:560px;max-height:calc(100vh - 120px);background:#fff;border-radius:16px;box-shadow:0 20px 60px rgba(15,23,42,.18);z-index:2147483647;display:flex;flex-direction:column;overflow:hidden;font-family:system-ui,-apple-system,"PingFang SC","Microsoft YaHei",sans-serif;font-size:14px;color:#0f172a}\n' +
'.gchat-head{display:flex;align-items:center;justify-content:space-between;padding:14px 16px;background:#3b82f6;color:#fff}\n' +
'.gchat-head__left{display:flex;align-items:center;gap:8px}\n' +
'.gchat-avatar{width:32px;height:32px;border-radius:50%;background:#fff;color:#3b82f6;display:flex;align-items:center;justify-content:center;font-weight:700;overflow:hidden}\n' +
'.gchat-avatar img{width:100%;height:100%;object-fit:cover}\n' +
'.gchat-head__title{font-weight:600}\n' +
'.gchat-head__badge{font-size:11px;background:rgba(255,255,255,.2);padding:1px 6px;border-radius:999px;margin-left:6px}\n' +
'.gchat-close{background:transparent;color:#fff;border:0;font-size:20px;cursor:pointer;padding:4px}\n' +
'.gchat-body{flex:1;overflow-y:auto;padding:16px;background:#f8fafc;display:flex;flex-direction:column;gap:10px}\n' +
'.gchat-msg{max-width:80%;padding:10px 14px;border-radius:14px;line-height:1.55;word-wrap:break-word;white-space:pre-wrap}\n' +
'.gchat-msg--ai{background:#fff;border:1px solid #e2e8f0;align-self:flex-start;border-bottom-left-radius:4px}\n' +
'.gchat-msg--ai p{margin:0 0 8px 0}\n' +
'.gchat-msg--ai p:last-child{margin-bottom:0}\n' +
'.gchat-msg--ai h1,.gchat-msg--ai h2,.gchat-msg--ai h3,.gchat-msg--ai h4{margin:10px 0 6px 0;font-weight:600;line-height:1.3}\n' +
'.gchat-msg--ai h1{font-size:16px}\n' +
'.gchat-msg--ai h2{font-size:15px}\n' +
'.gchat-msg--ai h3,.gchat-msg--ai h4{font-size:14px}\n' +
'.gchat-msg--ai ul,.gchat-msg--ai ol{margin:6px 0;padding-left:22px}\n' +
'.gchat-msg--ai li{margin:2px 0}\n' +
'.gchat-msg--ai code{background:#f1f5f9;padding:1px 6px;border-radius:4px;font-size:.9em;font-family:ui-monospace,SFMono-Regular,Menlo,monospace}\n' +
'.gchat-msg--ai pre{background:#f1f5f9;padding:10px 12px;border-radius:8px;overflow-x:auto;margin:8px 0}\n' +
'.gchat-msg--ai pre code{background:transparent;padding:0}\n' +
'.gchat-msg--ai blockquote{border-left:3px solid #cbd5e1;padding:2px 10px;color:#64748b;margin:6px 0;background:#f8fafc;border-radius:0 6px 6px 0}\n' +
'.gchat-msg--ai a{color:#3b82f6;text-decoration:underline}\n' +
'.gchat-msg--ai strong{font-weight:600;color:#0f172a}\n' +
'.gchat-msg--ai .gchat-cit-ref{display:inline-block;background:#dbeafe;color:#1e40af;padding:0 5px;border-radius:4px;font-size:11px;font-weight:600;margin:0 1px}\n' +
'.gchat-msg--user{background:#3b82f6;color:#fff;align-self:flex-end;border-bottom-right-radius:4px}\n' +
'.gchat-cit{margin-top:8px;font-size:12px;color:#64748b}\n' +
'.gchat-cit__head{font-weight:600;margin-bottom:4px}\n' +
'.gchat-cit__item{display:block;padding:2px 0}\n' +
'.gchat-fb{margin-top:6px;display:flex;gap:6px}\n' +
'.gchat-fb button{background:transparent;border:1px solid #e2e8f0;border-radius:6px;cursor:pointer;font-size:12px;padding:2px 8px;color:#64748b}\n' +
'.gchat-fb button.active{background:#3b82f6;color:#fff;border-color:#3b82f6}\n' +
'.gchat-presets{display:flex;flex-wrap:wrap;gap:6px;margin-top:10px}\n' +
'.gchat-presets__btn{background:#fff;border:1px solid #cbd5e1;color:#0f172a;font-size:12.5px;padding:6px 12px;border-radius:999px;cursor:pointer;line-height:1.3;transition:all .15s;font-family:inherit}\n' +
'.gchat-presets__btn:hover{border-color:#3b82f6;color:#3b82f6;background:#eff6ff}\n' +
'.gchat-lead{margin-top:10px;padding:12px;background:#f0f9ff;border:1px solid #bfdbfe;border-radius:10px}\n' +
'.gchat-lead h4{margin:0 0 8px 0;font-size:13px;font-weight:600;color:#1e40af}\n' +
'.gchat-lead input{width:100%;padding:6px 10px;margin-bottom:6px;border:1px solid #cbd5e1;border-radius:6px;font-size:13px;font-family:inherit}\n' +
'.gchat-lead button{width:100%;padding:8px;background:#3b82f6;color:#fff;border:0;border-radius:6px;cursor:pointer;font-size:13px}\n' +
'.gchat-input{padding:12px 16px;border-top:1px solid #e2e8f0;background:#fff;display:flex;gap:8px}\n' +
'.gchat-input textarea{flex:1;resize:none;border:1px solid #e2e8f0;border-radius:8px;padding:8px 12px;font-family:inherit;font-size:14px;outline:none;line-height:1.4;max-height:80px}\n' +
'.gchat-input textarea:focus{border-color:#3b82f6}\n' +
'.gchat-input button{background:#3b82f6;color:#fff;border:0;border-radius:8px;padding:0 16px;cursor:pointer;font-weight:500}\n' +
'.gchat-input button:disabled{background:#cbd5e1;cursor:not-allowed}\n' +
'.gchat-loading{display:inline-flex;align-items:center;gap:8px;color:#64748b;font-size:13px;padding:2px 0}\n' +
'.gchat-spinner{width:14px;height:14px;border:2px solid #e2e8f0;border-top-color:#3b82f6;border-radius:50%;animation:gchat-spin .8s linear infinite;flex:none}\n' +
'@keyframes gchat-spin{to{transform:rotate(360deg)}}\n' +
'.gchat-footer-hint{text-align:center;font-size:11px;color:#94a3b8;padding:6px 0}';

  var styleEl = document.createElement('style');
  styleEl.textContent = css;
  document.head.appendChild(styleEl);

  // ─── DOM 构建 ──────────────────────────────────────────────────────
  var bubble = document.createElement('button');
  bubble.className = 'gchat-bubble';
  bubble.setAttribute('aria-label', 'AI 客服');
  bubble.textContent = '💬';
  document.body.appendChild(bubble);

  var panel = null;
  var session = null; // { id, agentName, agentAvatar, welcome }
  var initialized = false;

  bubble.addEventListener('click', function () {
    if (!panel) openPanel();
    else closePanel();
  });

  async function openPanel() {
    if (!initialized) {
      try {
        var resp = await fetch(BASE + '/api/v1/public/sites/' + encodeURIComponent(SITE) + '/chat/init', {
          method: 'POST',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({
            visitor_id: getVisitorID(),
            locale: navigator.language || 'zh-CN',
            referer: document.referrer || '',
            path: location.pathname,
          }),
        });
        var d = await resp.json();
        if (!d.enabled) { console.info('[geo-chat] disabled on this site or page'); return; }
        session = {
          id: d.session_id, agentName: d.agent_name || '小元',
          agentAvatar: d.agent_avatar || '', welcome: d.welcome_message || '',
          presets: Array.isArray(d.preset_questions) ? d.preset_questions : [],
        };
        initialized = true;
      } catch (e) {
        console.warn('[geo-chat] init failed', e);
        return;
      }
    }
    renderPanel();
  }

  function closePanel() {
    if (panel) { panel.remove(); panel = null; }
  }

  function renderPanel() {
    panel = document.createElement('div');
    panel.className = 'gchat-panel';
    panel.innerHTML = ''
      + '<div class="gchat-head">'
      + '  <div class="gchat-head__left">'
      + '    <div class="gchat-avatar"></div>'
      + '    <span class="gchat-head__title"></span>'
      + '    <span class="gchat-head__badge">AI ⚡</span>'
      + '  </div>'
      + '  <button class="gchat-close" aria-label="关闭">×</button>'
      + '</div>'
      + '<div class="gchat-body"></div>'
      + '<div class="gchat-input">'
      + '  <textarea rows="1" placeholder="按 Enter 发送 · Shift+Enter 换行"></textarea>'
      + '  <button>发送</button>'
      + '</div>'
      + '<div class="gchat-footer-hint">AI 助手 · 回答仅供参考</div>';
    document.body.appendChild(panel);

    var avatar = panel.querySelector('.gchat-avatar');
    if (session.agentAvatar) {
      var img = document.createElement('img');
      img.src = session.agentAvatar;
      img.alt = session.agentName;
      avatar.appendChild(img);
    } else {
      avatar.textContent = (session.agentName || 'AI').slice(0, 1).toUpperCase();
    }
    panel.querySelector('.gchat-head__title').textContent = session.agentName;
    panel.querySelector('.gchat-close').addEventListener('click', closePanel);

    var body = panel.querySelector('.gchat-body');
    if (session.welcome) {
      var welcomeDiv = appendMsg('ai', session.welcome);
      // 预设问题作为快捷按钮挂在欢迎语下
      if (session.presets && session.presets.length) {
        var box = document.createElement('div');
        box.className = 'gchat-presets';
        session.presets.forEach(function (q) {
          var b = document.createElement('button');
          b.className = 'gchat-presets__btn';
          b.textContent = q;
          b.addEventListener('click', function () {
            box.remove(); // 点击后整组消失,避免占空间
            appendMsg('user', q);
            streamReply(q);
          });
          box.appendChild(b);
        });
        welcomeDiv.appendChild(box);
      }
    }

    var textarea = panel.querySelector('textarea');
    var btn = panel.querySelector('.gchat-input button');
    textarea.addEventListener('keydown', function (e) {
      if (e.key === 'Enter' && !e.shiftKey) { e.preventDefault(); send(); }
    });
    btn.addEventListener('click', send);
    setTimeout(function () { textarea.focus(); }, 50);

    function send() {
      var text = textarea.value.trim();
      if (!text) return;
      textarea.value = '';
      appendMsg('user', text);
      streamReply(text);
    }
  }

  function appendMsg(who, text) {
    var body = panel.querySelector('.gchat-body');
    var div = document.createElement('div');
    div.className = 'gchat-msg gchat-msg--' + (who === 'user' ? 'user' : 'ai');
    if (who === 'user') {
      // 用户输入永远走 textContent,挡 XSS
      div.textContent = text;
    } else {
      // AI 输出走极简 markdown(已 escape 过的 HTML 安全)
      div.innerHTML = renderMarkdown(text);
    }
    body.appendChild(div);
    body.scrollTop = body.scrollHeight;
    return div;
  }

  // 设置 AI 消息内容(流式时反复调用)。
  // 流式期间用纯文本提升性能,完成后再渲染 markdown。
  function setMsgStreaming(div, text) {
    div.textContent = text;
  }
  function finalizeMsg(div, text) {
    div.innerHTML = renderMarkdown(text);
  }

  // ─── 极简 markdown 渲染(纯 vanilla,no dep) ────────────────────────
  // 支持:H1-H4 / **bold** / *italic* / `code` / [link](url) / 列表 / 引用 / 段落 / 代码块
  // 安全:先全文 html-escape,再做 markdown 模式匹配回写标签;链接 URL 白名单(http/https/相对/mailto/tel)
  function escapeHTML(s) {
    return s.replace(/[&<>"']/g, function (c) {
      return { '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[c];
    });
  }
  function isSafeURL(u) {
    u = (u || '').trim();
    if (!u) return false;
    if (u[0] === '/' || u[0] === '#') return true;
    var lower = u.toLowerCase();
    return /^(https?:|mailto:|tel:)/i.test(lower);
  }
  function inlineMD(s) {
    // 行内代码先(防止其中 ** 被吃)
    s = s.replace(/`([^`]+)`/g, function (_, c) { return '<code>' + c + '</code>'; });
    // 粗体 **x** / 斜体 *x*
    s = s.replace(/\*\*([^*\n]+)\*\*/g, '<strong>$1</strong>');
    s = s.replace(/(^|[^*])\*([^*\n]+)\*(?!\*)/g, '$1<em>$2</em>');
    // 链接 [t](u) — 校验 URL
    s = s.replace(/\[([^\]]+)\]\(([^)]+)\)/g, function (_, t, u) {
      if (!isSafeURL(u)) return t;
      return '<a href="' + u + '" target="_blank" rel="noopener">' + t + '</a>';
    });
    // 引用编号 [1][2] 高亮成 chip
    s = s.replace(/\[(\d+)\]/g, '<span class="gchat-cit-ref">[$1]</span>');
    return s;
  }
  function renderMarkdown(src) {
    if (!src) return '';
    var lines = escapeHTML(src).split('\n');
    var out = [];
    var inUL = false, inOL = false, inPre = false, para = [];
    function flushPara() {
      if (!para.length) return;
      out.push('<p>' + inlineMD(para.join(' ')) + '</p>');
      para = [];
    }
    function closeLists() {
      if (inUL) { out.push('</ul>'); inUL = false; }
      if (inOL) { out.push('</ol>'); inOL = false; }
    }
    for (var i = 0; i < lines.length; i++) {
      var ln = lines[i];
      var t = ln.trim();
      // 代码块
      if (t.indexOf('```') === 0) {
        flushPara(); closeLists();
        if (inPre) { out.push('</code></pre>'); inPre = false; }
        else { out.push('<pre><code>'); inPre = true; }
        continue;
      }
      if (inPre) { out.push(ln); continue; }
      // 空行
      if (t === '') { flushPara(); closeLists(); continue; }
      // 标题
      var mH = /^(#{1,4})\s+(.+)$/.exec(t);
      if (mH) {
        flushPara(); closeLists();
        var lv = mH[1].length;
        out.push('<h' + lv + '>' + inlineMD(mH[2]) + '</h' + lv + '>');
        continue;
      }
      // 引用
      if (t.indexOf('> ') === 0) {
        flushPara(); closeLists();
        out.push('<blockquote>' + inlineMD(t.slice(2)) + '</blockquote>');
        continue;
      }
      // 无序列表
      if (t.indexOf('- ') === 0 || t.indexOf('* ') === 0) {
        flushPara();
        if (inOL) { out.push('</ol>'); inOL = false; }
        if (!inUL) { out.push('<ul>'); inUL = true; }
        out.push('<li>' + inlineMD(t.slice(2).trim()) + '</li>');
        continue;
      }
      // 有序列表 "1. "
      var mOL = /^(\d+)\.\s+(.+)$/.exec(t);
      if (mOL) {
        flushPara();
        if (inUL) { out.push('</ul>'); inUL = false; }
        if (!inOL) { out.push('<ol>'); inOL = true; }
        out.push('<li>' + inlineMD(mOL[2]) + '</li>');
        continue;
      }
      // 普通行 → 段落 buffer
      closeLists();
      para.push(t);
    }
    flushPara(); closeLists();
    if (inPre) out.push('</code></pre>');
    return out.join('\n');
  }

  function appendTyping() {
    var body = panel.querySelector('.gchat-body');
    var div = document.createElement('div');
    div.className = 'gchat-msg gchat-msg--ai';
    div.innerHTML = '<div class="gchat-loading"><span class="gchat-spinner"></span><span>正在思考...</span></div>';
    body.appendChild(div);
    body.scrollTop = body.scrollHeight;
    return div;
  }

  async function streamReply(userText) {
    var typing = appendTyping();
    var aiDiv = null;
    var fullText = '';
    var citations = null;
    var lastMessageID = 0;
    try {
      var resp = await fetch(BASE + '/api/v1/public/sites/' + encodeURIComponent(SITE) + '/chat/send', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json', 'Accept': 'text/event-stream' },
        body: JSON.stringify({
          session_id: session.id,
          message: userText,
          page_path: location.pathname,
        }),
      });
      if (!resp.ok || !resp.body) {
        var err = await resp.text().catch(function () { return ''; });
        typing.textContent = '出错了:' + (err || resp.status);
        return;
      }
      var reader = resp.body.getReader();
      var decoder = new TextDecoder('utf-8');
      var buf = '';
      while (true) {
        var ck = await reader.read();
        if (ck.done) break;
        buf += decoder.decode(ck.value, { stream: true });
        var idx;
        while ((idx = buf.indexOf('\n\n')) >= 0) {
          var raw = buf.slice(0, idx); buf = buf.slice(idx + 2);
          var line = raw.split('\n').find(function (l) { return l.indexOf('data:') === 0; });
          if (!line) continue;
          var payload = line.slice(5).trim();
          if (!payload) continue;
          try {
            var ev = JSON.parse(payload);
            handleEvent(ev);
          } catch (_) {}
        }
      }
    } catch (e) {
      // typing 在 delta/done/error 事件分支可能已经被 nullify,要先判空再读 .parentNode。
      if (typing && typing.parentNode) typing.textContent = '网络异常,请重试';
      else appendMsg('ai', '网络异常,请重试');
    }

    function handleEvent(ev) {
      switch (ev.type) {
        case 'start':
          // citations 仍接收,保留给后端运营分析使用,但前端不再渲染给访客。
          citations = ev.citations || [];
          // 'start' 时不动 typing — 后端从开始到首个 delta 之间可能还要数秒,
          // 让 "正在思考..." 一直留到真正有字出来,用户才有明确的等待反馈。
          break;
        case 'delta':
          if (typing && typing.parentNode) { typing.remove(); typing = null; }
          if (!aiDiv) aiDiv = appendMsg('ai', '');
          fullText += ev.text || '';
          // 流式期间用 textContent 保持性能 + 防止半完整 markdown 残缺渲染
          setMsgStreaming(aiDiv, fullText);
          var bodyEl = panel.querySelector('.gchat-body');
          bodyEl.scrollTop = bodyEl.scrollHeight;
          break;
        case 'done':
          if (typing && typing.parentNode) { typing.remove(); typing = null; }
          // 后端可能不发 delta 直接 done(如缓存命中 / 错误兜底),保证 aiDiv 存在,
          // 否则下面 renderFeedback / renderLeadCard 会在 null 上 appendChild 崩。
          if (!aiDiv) aiDiv = appendMsg('ai', fullText || '');
          else finalizeMsg(aiDiv, fullText);
          lastMessageID = ev.message_id || 0;
          // 故意不调 renderCitations:前端不向访客展示知识库引用条目。
          // citations 仍可被自定义脚本读取(如 site 数据分析)。
          if (lastMessageID) renderFeedback(aiDiv, lastMessageID);
          // 简单意向检测:回答里出现关键词 → 自动展示留资卡
          if (/(留个|手机号|电话|联系您|咨询|顾问|微信)/.test(fullText)) {
            renderLeadCard(aiDiv);
          }
          break;
        case 'error':
          if (typing && typing.parentNode) { typing.remove(); typing = null; }
          appendMsg('ai', '出错了:' + (ev.message || '未知'));
          break;
      }
    }
  }

  function renderCitations(parentDiv, items) {
    var box = document.createElement('div');
    box.className = 'gchat-cit';
    var head = document.createElement('div');
    head.className = 'gchat-cit__head';
    head.textContent = '引用来源:';
    box.appendChild(head);
    items.forEach(function (c) {
      var span = document.createElement('span');
      span.className = 'gchat-cit__item';
      span.textContent = '[' + c.index + '] ' + (c.title || '') + ' · ' + (c.snippet || '').slice(0, 60);
      box.appendChild(span);
    });
    parentDiv.appendChild(box);
  }

  function renderFeedback(parentDiv, msgID) {
    var fb = document.createElement('div');
    fb.className = 'gchat-fb';
    ['up', 'down'].forEach(function (val) {
      var b = document.createElement('button');
      b.textContent = val === 'up' ? '👍 有用' : '👎 没帮到';
      b.addEventListener('click', function () {
        Array.prototype.forEach.call(fb.querySelectorAll('button'), function (x) { x.classList.remove('active'); });
        b.classList.add('active');
        fetch(BASE + '/api/v1/public/sites/' + encodeURIComponent(SITE) + '/chat/feedback', {
          method: 'POST',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({ message_id: msgID, value: val }),
        });
      });
      fb.appendChild(b);
    });
    parentDiv.appendChild(fb);
  }

  function renderLeadCard(parentDiv) {
    if (parentDiv.querySelector('.gchat-lead')) return;
    var card = document.createElement('div');
    card.className = 'gchat-lead';
    card.innerHTML = ''
      + '<h4>留下联系方式,我们尽快联系您</h4>'
      + '<input type="text" name="name" placeholder="姓名(可选)">'
      + '<input type="tel" name="phone" placeholder="手机号">'
      + '<input type="email" name="email" placeholder="邮箱(可选)">'
      + '<button>提交</button>';
    var inputs = card.querySelectorAll('input');
    var btn = card.querySelector('button');
    btn.addEventListener('click', function () {
      var data = {};
      Array.prototype.forEach.call(inputs, function (i) { data[i.name] = i.value.trim(); });
      if (!data.phone && !data.email) { btn.textContent = '请至少填手机或邮箱'; return; }
      data.session_id = session.id;
      data.message = 'AI 客服中留资';
      btn.disabled = true; btn.textContent = '提交中...';
      fetch(BASE + '/api/v1/public/sites/' + encodeURIComponent(SITE) + '/chat/lead', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(data),
      }).then(function (r) { return r.json().catch(function () { return {}; }); })
        .then(function (d) {
          if (d.ok) { card.innerHTML = '<h4>✅ 已收到,稍后联系您</h4>'; }
          else { btn.disabled = false; btn.textContent = '提交失败,重试'; }
        });
    });
    parentDiv.appendChild(card);
  }
})();
