"use strict";

(function () {
  const DEFAULT_SELECTORS = [
    ".webcast-chatroom___items",
    ".webcast-chatroom___list",
    "[class*='chatroom___items']",
    "[class*='chatroom___list']",
    "[data-e2e='chat-room-list']",
  ];

  const DEDUP_WINDOW_MS = 30000;
  const DEDUP_MAX_SIZE = 200;

  let config = {
    enabled: false,
    customSelector: "",
  };

  let observer = null;
  let observedContainer = null;
  let pendingNodes = [];
  let rafScheduled = false;
  let flushTimer = null;
  let outboundQueue = [];
  const seenMap = new Map();

  function cleanDedup(now) {
    for (const [k, ts] of seenMap.entries()) {
      if (now - ts > DEDUP_WINDOW_MS) {
        seenMap.delete(k);
      }
    }
    while (seenMap.size > DEDUP_MAX_SIZE) {
      const oldestKey = seenMap.keys().next().value;
      if (oldestKey === undefined) break;
      seenMap.delete(oldestKey);
    }
  }

  function isDuplicate(key) {
    const now = Date.now();
    cleanDedup(now);
    if (seenMap.has(key)) return true;
    seenMap.set(key, now);
    return false;
  }

  function parseChatNode(node) {
    if (!node || node.nodeType !== Node.ELEMENT_NODE) return null;
    const raw = (node.innerText || node.textContent || "").replace(/\s+/g, " ").trim();
    if (!raw || raw.length < 2 || raw.length > 260) return null;

    // Ignore typical system announcements
    if (/^(欢迎来到直播间|抖音严禁|主播已开启|本场点赞|点赞了主播)/.test(raw)) {
      return null;
    }

    // 1. Detect viewer join messages (e.g. "小美 来了", "小美 进入直播间")
    const joinMatch = raw.match(/^(.{1,28}?)\s*(?:来了|进入了?直播间|加入直播间)$/);
    if (joinMatch) {
      const nickname = joinMatch[1].replace(/[:：]+$/, "").trim();
      if (!nickname) return null;
      return { type: "join", nickname, content: "" };
    }

    // 2. Detect comment messages separated by Chinese/ASCII colon (e.g. "小美：这个多少钱？")
    const commentMatch = raw.match(/^(.{1,28}?)\s*[：:]\s*(.+)$/);
    if (commentMatch) {
      const nickname = commentMatch[1].trim();
      const content = commentMatch[2].trim();
      if (!nickname || !content) return null;
      if (/^(送出了?|点亮了|分享了直播间|关注了主播)/.test(content)) return null;
      return { type: "comment", nickname, content };
    }

    return null;
  }

  function scheduleFlush() {
    if (flushTimer) return;
    flushTimer = setTimeout(async () => {
      flushTimer = null;
      if (!config.enabled || outboundQueue.length === 0) {
        outboundQueue = [];
        return;
      }
      const batch = outboundQueue.splice(0, 12);
      try {
        await chrome.runtime.sendMessage({ type: "DANMAKU_BATCH", events: batch });
      } catch (_) {
        // Extension context may be reloading; drop gracefully
      }
      if (outboundQueue.length > 0) scheduleFlush();
    }, 350);
  }

  function processPendingNodes() {
    rafScheduled = false;
    if (!config.enabled) {
      pendingNodes = [];
      return;
    }

    const batchNodes = pendingNodes.splice(0, 30);
    for (const node of batchNodes) {
      const parsed = parseChatNode(node);
      if (!parsed) continue;
      const dedupKey = `${parsed.type}|${parsed.nickname}|${parsed.content}`;
      if (isDuplicate(dedupKey)) continue;
      outboundQueue.push(parsed);
    }

    if (outboundQueue.length > 0) {
      scheduleFlush();
    }

    if (pendingNodes.length > 0) {
      rafScheduled = true;
      requestAnimationFrame(processPendingNodes);
    }
  }

  function findChatContainer() {
    const candidates = [];
    if (config.customSelector && config.customSelector.trim()) {
      candidates.push(config.customSelector.trim());
    }
    candidates.push(...DEFAULT_SELECTORS);

    for (const sel of candidates) {
      try {
        const el = document.querySelector(sel);
        if (el) return el;
      } catch (_) {}
    }
    return null;
  }

  function disconnectObserver() {
    if (observer) {
      observer.disconnect();
      observer = null;
    }
    observedContainer = null;
  }

  function attachObserver() {
    if (!config.enabled) {
      disconnectObserver();
      return;
    }

    const container = findChatContainer();
    if (!container) return;
    if (container === observedContainer && observer) return;

    disconnectObserver();
    observedContainer = container;

    observer = new MutationObserver((mutations) => {
      if (!config.enabled) return;
      for (const m of mutations) {
        for (const added of m.addedNodes) {
          if (added.nodeType === Node.ELEMENT_NODE) {
            pendingNodes.push(added);
          }
        }
      }
      if (pendingNodes.length > 0 && !rafScheduled) {
        rafScheduled = true;
        requestAnimationFrame(processPendingNodes);
      }
    });

    observer.observe(container, { childList: true, subtree: true });
  }

  async function syncConfig() {
    try {
      const stored = await chrome.storage.local.get(["enabled", "customSelector"]);
      config.enabled = !!stored.enabled;
      config.customSelector = stored.customSelector || "";
      attachObserver();
    } catch (_) {}
  }

  chrome.storage.onChanged.addListener((changes, areaName) => {
    if (areaName !== "local") return;
    if (changes.enabled) config.enabled = !!changes.enabled.newValue;
    if (changes.customSelector) config.customSelector = changes.customSelector.newValue || "";
    attachObserver();
  });

  // Re-attach if Douyin SPA re-mounts the chatroom DOM
  setInterval(() => {
    if (config.enabled && (!observedContainer || !document.contains(observedContainer))) {
      attachObserver();
    }
  }, 3000);

  syncConfig();
})();
