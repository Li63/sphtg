"use strict";

const DEFAULT_CONFIG = {
  enabled: false,
  webhookUrl: "http://127.0.0.1:8088/api/webhook/event",
  webhookToken: "",
  customSelector: "",
  stats: {
    sentCount: 0,
    errorCount: 0,
    lastEventText: "",
    lastError: "",
    lastSentAt: "",
  },
};

function isAllowedLocalWebhook(urlStr) {
  try {
    const parsed = new URL(urlStr);
    const allowedHosts = ["127.0.0.1", "localhost"];
    return parsed.protocol === "http:" && allowedHosts.includes(parsed.hostname) && parsed.port === "8088";
  } catch (_) {
    return false;
  }
}

async function readStorage() {
  const stored = await chrome.storage.local.get(Object.keys(DEFAULT_CONFIG));
  return {
    enabled: stored.enabled ?? DEFAULT_CONFIG.enabled,
    webhookUrl: stored.webhookUrl || DEFAULT_CONFIG.webhookUrl,
    webhookToken: stored.webhookToken || DEFAULT_CONFIG.webhookToken,
    customSelector: stored.customSelector || DEFAULT_CONFIG.customSelector,
    stats: { ...DEFAULT_CONFIG.stats, ...(stored.stats || {}) },
  };
}

async function updateBadge(enabled, hasError = false) {
  try {
    if (!enabled) {
      await chrome.action.setBadgeText({ text: "" });
      return;
    }
    await chrome.action.setBadgeText({ text: hasError ? "ERR" : "ON" });
    await chrome.action.setBadgeBackgroundColor({ color: hasError ? "#dc2626" : "#14b8a6" });
  } catch (_) {}
}

async function postWebhookEvent(config, payload) {
  if (!isAllowedLocalWebhook(config.webhookUrl)) {
    throw new Error("Webhook 地址必须为 http://127.0.0.1:8088/* 或 http://localhost:8088/*");
  }
  const headers = { "Content-Type": "application/json" };
  if (config.webhookToken) {
    headers["X-Webhook-Token"] = config.webhookToken;
  }

  const res = await fetch(config.webhookUrl, {
    method: "POST",
    headers,
    body: JSON.stringify(payload),
  });

  if (!res.ok) {
    const errText = await res.text().catch(() => "");
    throw new Error(`HTTP ${res.status} ${errText.slice(0, 120)}`);
  }
  return await res.json().catch(() => ({ ok: true }));
}

chrome.runtime.onInstalled.addListener(async () => {
  try {
    const existing = await chrome.storage.local.get(Object.keys(DEFAULT_CONFIG));
    const toInit = {};
    for (const [k, v] of Object.entries(DEFAULT_CONFIG)) {
      if (existing[k] === undefined) toInit[k] = v;
    }
    if (Object.keys(toInit).length > 0) {
      await chrome.storage.local.set(toInit);
    }
    const cfg = await readStorage();
    await updateBadge(cfg.enabled, false);
  } catch (err) {
    console.error("[LiveKit Extension] onInstalled error:", err);
  }
});

chrome.storage.onChanged.addListener(async (changes, areaName) => {
  if (areaName !== "local") return;
  if (changes.enabled) {
    await updateBadge(!!changes.enabled.newValue, false);
  }
});

chrome.runtime.onMessage.addListener((message, _sender, sendResponse) => {
  (async () => {
    try {
      if (!message || !message.type) {
        sendResponse({ ok: false, error: "Invalid message" });
        return;
      }

      if (message.type === "DANMAKU_BATCH") {
        const config = await readStorage();
        if (!config.enabled) {
          sendResponse({ ok: true, skipped: true });
          return;
        }
        const events = Array.isArray(message.events) ? message.events : [];
        let sent = 0;
        let failed = 0;
        let lastEventText = config.stats.lastEventText;
        let lastError = "";

        for (const ev of events) {
          try {
            await postWebhookEvent(config, {
              type: ev.type === "join" ? "join" : "comment",
              nickname: String(ev.nickname || "观众").slice(0, 40),
              content: ev.type === "join" ? "" : String(ev.content || "").slice(0, 200),
            });
            sent += 1;
            lastEventText =
              ev.type === "join"
                ? `[进场] ${ev.nickname}`
                : `[评论] ${ev.nickname}: ${ev.content}`;
          } catch (err) {
            failed += 1;
            lastError = err.message || String(err);
          }
        }

        const nextStats = {
          sentCount: (config.stats.sentCount || 0) + sent,
          errorCount: (config.stats.errorCount || 0) + failed,
          lastEventText,
          lastError: failed > 0 ? lastError : "",
          lastSentAt: new Date().toLocaleTimeString(),
        };
        await chrome.storage.local.set({ stats: nextStats });
        await updateBadge(config.enabled, failed > 0 && sent === 0);
        sendResponse({ ok: failed === 0, sent, failed, lastError });
        return;
      }

      if (message.type === "TEST_WEBHOOK") {
        const stored = await readStorage();
        const testCfg = {
          ...stored,
          ...(message.config || {}),
        };
        const result = await postWebhookEvent(testCfg, {
          type: "comment",
          nickname: "扩展连通测试",
          content: "弹幕扩展连通测试消息",
        });
        sendResponse({ ok: true, result });
        return;
      }

      sendResponse({ ok: false, error: "Unknown message type" });
    } catch (err) {
      sendResponse({ ok: false, error: err.message || String(err) });
    }
  })();

  return true; // Keeps asynchronous sendResponse channel open
});
