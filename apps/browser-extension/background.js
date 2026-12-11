const EXT_VERSION = "2.2.0";
const GROUP_TITLE = "Macron";
const GROUP_COLOR = "blue";

let ws = null;
let reconnectTimer = null;
let pingTimer = null;
let macronGroupId = null;

async function getConfig() {
  const data = await chrome.storage.local.get({
    endpoint: "",
    token: "",
    autoPairedToken: "",
    approvedOrigins: [],
    autoShareAll: true,
    allowDownloads: true,
  });
  return data;
}

async function setConfig(patch) {
  await chrome.storage.local.set(patch);
}

async function readAutoConfig() {
  try {
    const res = await fetch(chrome.runtime.getURL("autoconfig.json"), { cache: "no-store" });
    if (!res.ok) return null;
    const data = await res.json();
    if (data && typeof data.endpoint === "string" && typeof data.pairingToken === "string" && data.endpoint && data.pairingToken) {
      return { endpoint: data.endpoint.trim(), token: data.pairingToken.trim() };
    }
  } catch {}
  return null;
}

async function syncAutoConfig(force = false) {
  const auto = await readAutoConfig();
  if (!auto) return await getConfig();
  const cur = await getConfig();
  const shouldSync =
    force ||
    !cur.endpoint ||
    !cur.token ||
    cur.autoPairedToken !== auto.token ||
    cur.endpoint !== auto.endpoint;
  if (shouldSync) {
    await setConfig({
      endpoint: auto.endpoint,
      token: auto.token,
      autoPairedToken: auto.token,
    });
    return await getConfig();
  }
  return cur;
}

function originOf(rawUrl) {
  try {
    const u = new URL(rawUrl);
    if (u.protocol === "http:" || u.protocol === "https:") return u.origin;
  } catch {}
  return "";
}

async function ensureMacronGroup(tabId) {
  try {
    if (macronGroupId !== null) {
      await chrome.tabs.group({ groupId: macronGroupId, tabIds: [tabId] });
      return macronGroupId;
    }
  } catch {
    macronGroupId = null;
  }
  const existing = await chrome.tabGroups.query({ title: GROUP_TITLE });
  if (existing.length > 0) {
    macronGroupId = existing[0].id;
    await chrome.tabs.group({ groupId: macronGroupId, tabIds: [tabId] });
    return macronGroupId;
  }
  const gid = await chrome.tabs.group({ tabIds: [tabId] });
  await chrome.tabGroups.update(gid, { title: GROUP_TITLE, color: GROUP_COLOR });
  macronGroupId = gid;
  return gid;
}

async function listSharedTabs() {
  const cfg = await getConfig();
  const groups = await chrome.tabGroups.query({ title: GROUP_TITLE });
  const groupIds = new Set(groups.map((g) => g.id));
  if (groups.length > 0) macronGroupId = groups[0].id;
  const allTabs = await chrome.tabs.query({});
  return allTabs
    .filter((t) => {
      if (groupIds.has(t.groupId)) return true;
      if (!cfg.autoShareAll) return false;
      return Boolean(originOf(t.url || ""));
    })
    .map((t) => ({
      id: t.id,
      url: t.url || "",
      title: t.title || "",
      active: Boolean(t.active),
    }));
}

function sendJSON(obj) {
  if (ws && ws.readyState === WebSocket.OPEN) {
    ws.send(JSON.stringify(obj));
  }
}

async function pushState() {
  const cfg = await getConfig();
  const tabs = await listSharedTabs();
  sendJSON({
    type: "state",
    browserName: "Chrome",
    extensionVersion: EXT_VERSION,
    autoShareAll: Boolean(cfg.autoShareAll),
    approvedOrigins: cfg.approvedOrigins || [],
    tabs,
  });
}

async function checkAllowed(url) {
  const origin = originOf(url);
  if (!origin) throw new Error("Only http(s) pages are supported");
  const cfg = await getConfig();
  if (cfg.autoShareAll) return origin;
  if (!(cfg.approvedOrigins || []).includes(origin)) {
    throw new Error(`Site ${origin} is not approved in Macron Browser Bridge popup`);
  }
  return origin;
}

async function resolveTargetTab(params = {}) {
  const tabs = await listSharedTabs();
  if (params.tabId !== undefined && params.tabId !== null) {
    const t = tabs.find((x) => x.id === Number(params.tabId));
    if (t) return t;
  }
  if (params.index !== undefined && params.index !== null) {
    const idx = Number(params.index);
    if (idx >= 0 && idx < tabs.length) return tabs[idx];
  }
  const active = tabs.find((t) => t.active) || tabs[0];
  if (active) return active;
  // Fall back to active Chrome http(s) tab if none yet
  const [cur] = await chrome.tabs.query({ active: true, currentWindow: true });
  if (cur?.id && originOf(cur.url || "")) {
    return { id: cur.id, url: cur.url || "", title: cur.title || "", active: true };
  }
  throw new Error("No open browser tab available in Chrome");
}

function waitForTabComplete(tabId, timeoutMs = 15000) {
  return new Promise((resolve) => {
    let done = false;
    const finish = () => {
      if (done) return;
      done = true;
      chrome.tabs.onUpdated.removeListener(onUpd);
      resolve();
    };
    const onUpd = (id, info) => {
      if (id === tabId && info.status === "complete") finish();
    };
    chrome.tabs.onUpdated.addListener(onUpd);
    setTimeout(finish, timeoutMs);
  });
}

async function takeSnapshot(tabId) {
  const [{ result }] = await chrome.scripting.executeScript({
    target: { tabId },
    func: () => {
      const items = [];
      const sels = "a[href],button,input:not([type=hidden]),select,textarea,[role=button],[role=link],[role=tab],[contenteditable=true]";
      let seq = 0;
      const esc = (s) => (window.CSS && CSS.escape ? CSS.escape(s) : String(s).replace(/([^\w-])/g, "\\$1"));
      const uniqueSel = (el, ref) => {
        if (el.id) {
          const cand = `#${esc(el.id)}`;
          if (document.querySelectorAll(cand).length === 1) return cand;
        }
        el.setAttribute("data-macron-ref", ref);
        return `[data-macron-ref="${ref}"]`;
      };
      for (const el of document.querySelectorAll(sels)) {
        const r = el.getBoundingClientRect();
        if (r.width <= 0 || r.height <= 0) continue;
        const s = getComputedStyle(el);
        if (s.display === "none" || s.visibility === "hidden" || parseFloat(s.opacity) === 0) continue;
        seq += 1;
        const ref = `ext:${seq}`;
        const tag = el.tagName.toLowerCase();
        const role = el.getAttribute("role") || tag;
        const text = (el.innerText || el.getAttribute("aria-label") || el.getAttribute("placeholder") || el.getAttribute("name") || "")
          .replace(/\s+/g, " ")
          .trim()
          .slice(0, 90);
        const type = el.getAttribute("type") || "";
        const val = tag === "input" || tag === "textarea" || tag === "select"
          ? (type === "password" ? (el.value ? "••••" : "") : String(el.value || "").slice(0, 60))
          : "";
        items.push({
          ref,
          tag,
          role,
          text,
          type,
          value: val,
          href: el.getAttribute("href") || "",
          sel: uniqueSel(el, ref),
        });
        if (items.length >= 160) break;
      }
      return {
        title: document.title,
        url: location.href,
        text: (document.body?.innerText || "").slice(0, 5000),
        items,
      };
    },
  });
  return result;
}

async function execInTab(tabId, func, args = [], world = "ISOLATED") {
  const res = await chrome.scripting.executeScript({
    target: { tabId },
    world,
    func,
    args,
  });
  return res?.[0]?.result;
}

async function handleCommand(cmd, params = {}) {
  switch (cmd) {
    case "list_tabs":
      return { tabs: await listSharedTabs() };

    case "open_tab": {
      const url = String(params.url || "https://www.google.com");
      await checkAllowed(url);
      const tab = await chrome.tabs.create({ url, active: true });
      await ensureMacronGroup(tab.id).catch(() => undefined);
      await waitForTabComplete(tab.id, 12000);
      await pushState();
      const page = await takeSnapshot(tab.id).catch(() => ({ url, title: "" }));
      return { id: tab.id, ...page };
    }

    case "focus_tab":
    case "switch_tab": {
      const tab = await resolveTargetTab(params);
      await chrome.tabs.update(tab.id, { active: true });
      await pushState();
      return { ok: true, id: tab.id, page: await takeSnapshot(tab.id).catch(() => ({ url: tab.url, title: tab.title })) };
    }

    case "close_tab": {
      const tab = await resolveTargetTab(params);
      await chrome.tabs.remove(tab.id);
      await pushState();
      return { ok: true };
    }

    case "navigate": {
      const url = String(params.url || "");
      let tab;
      try {
        tab = await resolveTargetTab(params);
      } catch {
        tab = null;
      }
      if (!tab) {
        await checkAllowed(url || "https://www.google.com");
        const created = await chrome.tabs.create({ url: url || "https://www.google.com", active: true });
        await ensureMacronGroup(created.id).catch(() => undefined);
        await waitForTabComplete(created.id, 12000);
        await pushState();
        return await takeSnapshot(created.id).catch(() => ({ url, title: "" }));
      }
      await chrome.tabs.update(tab.id, { active: true });
      const navAction = String(params.action || "").toLowerCase();
      if (navAction === "back") {
        await chrome.tabs.goBack(tab.id);
        await waitForTabComplete(tab.id, 8000);
      } else if (navAction === "forward") {
        await chrome.tabs.goForward(tab.id);
        await waitForTabComplete(tab.id, 8000);
      } else if (navAction === "reload") {
        await chrome.tabs.reload(tab.id);
        await waitForTabComplete(tab.id, 10000);
      } else {
        await checkAllowed(url);
        await chrome.tabs.update(tab.id, { url });
        await waitForTabComplete(tab.id, 12000);
      }
      await pushState();
      return await takeSnapshot(tab.id).catch(() => ({ url: tab.url, title: tab.title }));
    }

    case "snapshot": {
      const tab = await resolveTargetTab(params);
      await checkAllowed(tab.url);
      return await takeSnapshot(tab.id);
    }

    case "click": {
      const tab = await resolveTargetTab(params);
      await checkAllowed(tab.url);
      const sel = String(params.selector || "");
      const res = await execInTab(
        tab.id,
        (targetSel, x, y) => {
          const findEl = (q) => {
            if (!q) return null;
            if (/^ext:\d+$/.test(q)) {
              const direct = document.querySelector(`[data-macron-ref="${q}"]`);
              if (direct) return direct;
            }
            if (q.startsWith("text=")) {
              const needle = q.slice(5).replace(/^["']|["']$/g, "").trim().toLowerCase();
              for (const el of document.querySelectorAll("a,button,[role=button],input[type=submit],label")) {
                if ((el.innerText || el.value || "").toLowerCase().includes(needle)) return el;
              }
            }
            try {
              return document.querySelector(q);
            } catch {
              return null;
            }
          };
          let el = targetSel ? findEl(targetSel) : null;
          if (!el && typeof x === "number" && typeof y === "number") {
            el = document.elementFromPoint(x, y);
          }
          if (!el) return { error: `Element not found: ${targetSel || `${x},${y}`}` };
          el.scrollIntoView({ block: "center", inline: "center" });
          if (typeof el.focus === "function") el.focus();
          el.click();
          return { ok: true };
        },
        [sel, params.x ?? null, params.y ?? null],
      );
      if (res?.error) throw new Error(res.error);
      await new Promise((r) => setTimeout(r, 350));
      await pushState();
      return await takeSnapshot(tab.id);
    }

    case "fill":
    case "type": {
      const tab = await resolveTargetTab(params);
      await checkAllowed(tab.url);
      const sel = String(params.selector || "");
      const text = String(params.text ?? params.value ?? "");
      const submit = Boolean(params.submit);
      const res = await execInTab(
        tab.id,
        (targetSel, value, doSubmit) => {
          const el = targetSel
            ? (/^ext:\d+$/.test(targetSel) ? document.querySelector(`[data-macron-ref="${targetSel}"]`) : null) || document.querySelector(targetSel)
            : document.activeElement;
          if (!el) return { error: `Input element not found: ${targetSel}` };
          el.scrollIntoView({ block: "center", inline: "center" });
          el.focus();
          if ("value" in el) {
            const proto = el.tagName === "TEXTAREA" ? HTMLTextAreaElement.prototype : HTMLInputElement.prototype;
            const setter = Object.getOwnPropertyDescriptor(proto, "value")?.set;
            if (setter) setter.call(el, value);
            else el.value = value;
            el.dispatchEvent(new Event("input", { bubbles: true }));
            el.dispatchEvent(new Event("change", { bubbles: true }));
          } else if (el.isContentEditable) {
            el.textContent = value;
            el.dispatchEvent(new Event("input", { bubbles: true }));
          }
          if (doSubmit) {
            el.dispatchEvent(new KeyboardEvent("keydown", { key: "Enter", code: "Enter", keyCode: 13, bubbles: true }));
            el.dispatchEvent(new KeyboardEvent("keyup", { key: "Enter", code: "Enter", keyCode: 13, bubbles: true }));
            if (el.form && typeof el.form.requestSubmit === "function") el.form.requestSubmit();
          }
          return { ok: true };
        },
        [sel, text, submit],
      );
      if (res?.error) throw new Error(res.error);
      await new Promise((r) => setTimeout(r, submit ? 500 : 180));
      return await takeSnapshot(tab.id);
    }

    case "press": {
      const tab = await resolveTargetTab(params);
      await checkAllowed(tab.url);
      const key = String(params.key || "Enter");
      await execInTab(tab.id, (k) => {
        const target = document.activeElement || document.body;
        target.dispatchEvent(new KeyboardEvent("keydown", { key: k, bubbles: true }));
        target.dispatchEvent(new KeyboardEvent("keyup", { key: k, bubbles: true }));
        if (k === "Enter" && target && "form" in target && target.form) {
          target.form.requestSubmit?.();
        }
      }, [key]);
      await new Promise((r) => setTimeout(r, 250));
      return await takeSnapshot(tab.id);
    }

    case "scroll": {
      const tab = await resolveTargetTab(params);
      await checkAllowed(tab.url);
      const to = String(params.to || "").toLowerCase();
      const dy = Number(params.deltaY ?? (to === "up" ? -600 : to === "down" ? 600 : 0));
      await execInTab(tab.id, (mode, yOff, sel) => {
        if (sel) {
          const el = (/^ext:\d+$/.test(sel) ? document.querySelector(`[data-macron-ref="${sel}"]`) : null) || document.querySelector(sel);
          if (el) { el.scrollIntoView({ block: "center" }); return; }
        }
        if (mode === "top") window.scrollTo(0, 0);
        else if (mode === "bottom") window.scrollTo(0, document.documentElement.scrollHeight);
        else window.scrollBy(0, yOff || 520);
      }, [to, dy, String(params.selector || "")]);
      await new Promise((r) => setTimeout(r, 150));
      return await takeSnapshot(tab.id);
    }

    case "wait":
    case "wait_for": {
      const ms = Math.min(Number(params.ms || 600), 15000);
      await new Promise((r) => setTimeout(r, ms));
      const tab = await resolveTargetTab(params);
      return await takeSnapshot(tab.id);
    }

    case "eval": {
      const tab = await resolveTargetTab(params);
      await checkAllowed(tab.url);
      const script = String(params.script || "");
      const value = await execInTab(
        tab.id,
        (code) => {
          try {
            // Evaluate expression or function body in page MAIN world
            const fn = new Function(`return (${code})`);
            return { value: fn() };
          } catch {
            const fn = new Function(code);
            return { value: fn() };
          }
        },
        [script],
        "MAIN",
      );
      return { value: value?.value, page: await takeSnapshot(tab.id) };
    }

    case "screenshot": {
      const tab = await resolveTargetTab(params);
      await checkAllowed(tab.url);
      await chrome.tabs.update(tab.id, { active: true });
      const dataUrl = await chrome.tabs.captureVisibleTab(undefined, { format: "png" });
      return { dataUrl, page: await takeSnapshot(tab.id) };
    }

    default:
      throw new Error(`Unknown extension command: ${cmd}`);
  }
}

async function connect() {
  if (reconnectTimer) {
    clearTimeout(reconnectTimer);
    reconnectTimer = null;
  }
  const cfg = await syncAutoConfig();
  if (!cfg.endpoint || !cfg.token) {
    scheduleReconnect();
    return;
  }

  try {
    if (ws) ws.close();
  } catch {}

  const sep = cfg.endpoint.includes("?") ? "&" : "?";
  const url = `${cfg.endpoint}${sep}ext_token=${encodeURIComponent(cfg.token)}`;
  try {
    ws = new WebSocket(url);
  } catch {
    scheduleReconnect();
    return;
  }

  ws.addEventListener("open", async () => {
    const cur = await getConfig();
    sendJSON({
      type: "hello",
      browserName: "Chrome",
      extensionVersion: EXT_VERSION,
      autoShareAll: Boolean(cur.autoShareAll),
      approvedOrigins: cur.approvedOrigins || [],
      tabs: await listSharedTabs(),
    });
    if (pingTimer) clearInterval(pingTimer);
    pingTimer = setInterval(() => sendJSON({ type: "ping" }), 20000);
  });

  ws.addEventListener("message", async (ev) => {
    let msg;
    try {
      msg = JSON.parse(ev.data);
    } catch {
      return;
    }
    if (msg.type === "command") {
      try {
        const result = await handleCommand(msg.command, msg.params || {});
        sendJSON({ id: msg.id, type: "reply", ok: true, result });
      } catch (err) {
        sendJSON({ id: msg.id, type: "reply", ok: false, error: err?.message || String(err) });
      }
    }
  });

  ws.addEventListener("close", () => {
    if (pingTimer) clearInterval(pingTimer);
    pingTimer = null;
    ws = null;
    scheduleReconnect();
  });

  ws.addEventListener("error", () => {
    try { ws?.close(); } catch {}
  });
}

function scheduleReconnect() {
  if (reconnectTimer) return;
  reconnectTimer = setTimeout(() => {
    reconnectTimer = null;
    connect();
  }, 3000);
}

chrome.runtime.onInstalled.addListener(() => {
  syncAutoConfig(true).then(() => connect());
});

chrome.runtime.onStartup.addListener(() => {
  syncAutoConfig(true).then(() => connect());
});

chrome.tabs.onUpdated.addListener(() => { if (ws?.readyState === WebSocket.OPEN) pushState(); });
chrome.tabs.onRemoved.addListener(() => { if (ws?.readyState === WebSocket.OPEN) pushState(); });

chrome.runtime.onMessage.addListener((msg, _sender, sendResponse) => {
  (async () => {
    if (msg.type === "status") {
      const cfg = await syncAutoConfig();
      const [activeTab] = await chrome.tabs.query({ active: true, currentWindow: true });
      const currentOrigin = activeTab?.url ? originOf(activeTab.url) : "";
      sendResponse({
        connected: Boolean(ws && ws.readyState === WebSocket.OPEN),
        endpoint: cfg.endpoint,
        tokenSet: Boolean(cfg.token),
        autoShareAll: Boolean(cfg.autoShareAll),
        approvedOrigins: cfg.approvedOrigins || [],
        currentOrigin,
        tabs: await listSharedTabs(),
      });
      return;
    }
    if (msg.type === "connect") {
      await setConfig({ endpoint: msg.endpoint.trim(), token: msg.token.trim() });
      await connect();
      sendResponse({ ok: true });
      return;
    }
    if (msg.type === "reconnect_auto") {
      await syncAutoConfig(true);
      await connect();
      sendResponse({ ok: true });
      return;
    }
    if (msg.type === "disconnect") {
      await setConfig({ token: "", autoPairedToken: "" });
      try { ws?.close(); } catch {}
      ws = null;
      sendResponse({ ok: true });
      return;
    }
    if (msg.type === "toggle_share_all") {
      const cfg = await getConfig();
      const next = !Boolean(cfg.autoShareAll);
      await setConfig({ autoShareAll: next });
      await pushState();
      sendResponse({ autoShareAll: next });
      return;
    }
    if (msg.type === "toggle_origin") {
      const cfg = await getConfig();
      const list = new Set(cfg.approvedOrigins || []);
      if (list.has(msg.origin)) list.delete(msg.origin);
      else if (msg.origin) list.add(msg.origin);
      await setConfig({ approvedOrigins: [...list] });
      await pushState();
      sendResponse({ approvedOrigins: [...list] });
      return;
    }
    if (msg.type === "attach_current_tab") {
      const [activeTab] = await chrome.tabs.query({ active: true, currentWindow: true });
      if (activeTab?.id) {
        const orig = originOf(activeTab.url || "");
        if (orig) {
          const cfg = await getConfig();
          const list = new Set(cfg.approvedOrigins || []);
          list.add(orig);
          await setConfig({ approvedOrigins: [...list] });
        }
        await ensureMacronGroup(activeTab.id);
        await pushState();
      }
      sendResponse({ ok: true });
      return;
    }
  })();
  return true;
});

connect();
