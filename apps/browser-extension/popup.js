const statusPill = document.getElementById("status-pill");
const statusTxt = document.getElementById("status-txt");
const endpointInput = document.getElementById("endpoint");
const tokenInput = document.getElementById("token");
const connectBtn = document.getElementById("connect-btn");
const disconnectBtn = document.getElementById("disconnect-btn");
const reconnectBtn = document.getElementById("reconnect-btn");
const shareAllBtn = document.getElementById("share-all-btn");
const siteCard = document.getElementById("site-card");
const originEl = document.getElementById("current-origin");
const approveBtn = document.getElementById("approve-btn");
const attachBtn = document.getElementById("attach-btn");

let currentOrigin = "";

async function refresh() {
  const st = await chrome.runtime.sendMessage({ type: "status" });
  statusPill.classList.toggle("on", Boolean(st.connected));
  statusTxt.textContent = st.connected ? `Connected (${(st.tabs || []).length} tabs)` : "Disconnected";
  if (st.endpoint && !endpointInput.value) endpointInput.value = st.endpoint;

  const shareAll = Boolean(st.autoShareAll);
  shareAllBtn.textContent = shareAll ? "On" : "Off";
  shareAllBtn.classList.toggle("primary", shareAll);

  currentOrigin = st.currentOrigin || "";
  if (currentOrigin) {
    siteCard.style.display = "block";
    originEl.textContent = currentOrigin;
    const approved = shareAll || (st.approvedOrigins || []).includes(currentOrigin);
    approveBtn.textContent = shareAll ? "Allowed" : approved ? "Revoke" : "Approve";
    approveBtn.disabled = shareAll;
    approveBtn.classList.toggle("primary", !approved && !shareAll);
  } else {
    siteCard.style.display = "none";
  }
}

reconnectBtn.addEventListener("click", async () => {
  await chrome.runtime.sendMessage({ type: "reconnect_auto" });
  setTimeout(refresh, 400);
});

shareAllBtn.addEventListener("click", async () => {
  await chrome.runtime.sendMessage({ type: "toggle_share_all" });
  refresh();
});

connectBtn.addEventListener("click", async () => {
  await chrome.runtime.sendMessage({
    type: "connect",
    endpoint: endpointInput.value,
    token: tokenInput.value,
  });
  setTimeout(refresh, 400);
});

disconnectBtn.addEventListener("click", async () => {
  tokenInput.value = "";
  await chrome.runtime.sendMessage({ type: "disconnect" });
  refresh();
});

approveBtn.addEventListener("click", async () => {
  if (!currentOrigin) return;
  await chrome.runtime.sendMessage({ type: "toggle_origin", origin: currentOrigin });
  refresh();
});

attachBtn.addEventListener("click", async () => {
  await chrome.runtime.sendMessage({ type: "attach_current_tab" });
  refresh();
});

refresh();
