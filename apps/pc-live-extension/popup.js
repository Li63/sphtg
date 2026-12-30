"use strict";

const DEFAULT_URL = "http://127.0.0.1:8088/api/webhook/event";

const chkEnabled = document.getElementById("chkEnabled");
const txtWebhookUrl = document.getElementById("txtWebhookUrl");
const txtWebhookToken = document.getElementById("txtWebhookToken");
const txtSelector = document.getElementById("txtSelector");
const statusBadge = document.getElementById("statusBadge");
const msgBox = document.getElementById("msgBox");
const statCounts = document.getElementById("statCounts");
const statLastEvent = document.getElementById("statLastEvent");
const statLastError = document.getElementById("statLastError");
const btnSave = document.getElementById("btnSave");
const btnTest = document.getElementById("btnTest");

function showMsg(text, type = "ok") {
  msgBox.textContent = text;
  msgBox.className = `msg show ${type}`;
}

function renderStatusBadge(enabled) {
  statusBadge.textContent = enabled ? "监听中" : "未开启";
  statusBadge.classList.toggle("on", !!enabled);
}

function renderStats(stats = {}) {
  statCounts.textContent = `${stats.sentCount || 0} / ${stats.errorCount || 0}`;
  statLastEvent.textContent = stats.lastEventText
    ? `最近事件 (${stats.lastSentAt || ""})：${stats.lastEventText}`
    : "最近事件：暂无";
  statLastError.textContent = stats.lastError ? `最近错误：${stats.lastError}` : "";
}

async function loadState() {
  try {
    const data = await chrome.storage.local.get([
      "enabled",
      "webhookUrl",
      "webhookToken",
      "customSelector",
      "stats",
    ]);
    chkEnabled.checked = !!data.enabled;
    txtWebhookUrl.value = data.webhookUrl || DEFAULT_URL;
    txtWebhookToken.value = data.webhookToken || "";
    txtSelector.value = data.customSelector || "";
    renderStatusBadge(!!data.enabled);
    renderStats(data.stats || {});
  } catch (err) {
    showMsg(`读取配置失败：${err.message}`, "err");
  }
}

async function saveConfig(silent = false) {
  const payload = {
    enabled: chkEnabled.checked,
    webhookUrl: txtWebhookUrl.value.trim() || DEFAULT_URL,
    webhookToken: txtWebhookToken.value.trim(),
    customSelector: txtSelector.value.trim(),
  };
  await chrome.storage.local.set(payload);
  renderStatusBadge(payload.enabled);
  if (!silent) showMsg("配置已保存并立即生效", "ok");
  return payload;
}

chkEnabled.addEventListener("change", async () => {
  try {
    await saveConfig(true);
    showMsg(chkEnabled.checked ? "已开启抖音网页直播间弹幕监听" : "已暂停弹幕监听", "ok");
  } catch (err) {
    showMsg(`切换失败：${err.message}`, "err");
  }
});

btnSave.addEventListener("click", async () => {
  try {
    await saveConfig(false);
  } catch (err) {
    showMsg(`保存失败：${err.message}`, "err");
  }
});

btnTest.addEventListener("click", async () => {
  btnTest.disabled = true;
  btnTest.textContent = "测试中...";
  try {
    const cfg = await saveConfig(true);
    const res = await chrome.runtime.sendMessage({
      type: "TEST_WEBHOOK",
      config: cfg,
    });
    if (res?.ok) {
      showMsg("连通测试成功！本机 LiveKit 播控台已收到测试弹幕。", "ok");
    } else {
      showMsg(`连通失败：${res?.error || "未知错误"}`, "err");
    }
  } catch (err) {
    showMsg(`连通异常：${err.message}`, "err");
  } finally {
    btnTest.disabled = false;
    btnTest.textContent = "测试连通性";
  }
});

chrome.storage.onChanged.addListener((changes, areaName) => {
  if (areaName !== "local") return;
  if (changes.stats?.newValue) renderStats(changes.stats.newValue);
  if (changes.enabled) {
    chkEnabled.checked = !!changes.enabled.newValue;
    renderStatusBadge(!!changes.enabled.newValue);
  }
});

loadState();
