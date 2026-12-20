const wsBadge = document.getElementById("ws-badge");
const portalStatus = document.getElementById("portal-status");
const pkkCats = document.getElementById("pkk-cats");
const quotaEl = document.getElementById("quota");
const serverUrlInput = document.getElementById("server-url");
const tokenInput = document.getElementById("pairing-token");
const contributeInput = document.getElementById("contribute");
const autoConfirmInput = document.getElementById("auto-confirm");
const msgEl = document.getElementById("msg");

function renderState(res) {
  if (!res) return;
  const { settings, state } = res;
  serverUrlInput.value = settings.serverUrl || "http://localhost:8080";
  tokenInput.value = settings.pairingToken || "";
  contributeInput.checked = Boolean(settings.contributeScanning);
  autoConfirmInput.checked = Boolean(settings.autoConfirm);

  wsBadge.textContent = state.wsConnected ? "Połączono" : "Rozłączono";
  wsBadge.className = "badge " + (state.wsConnected ? "ok" : "warn");

  portalStatus.textContent = state.sessionActive ? "AKTYWNA ✓" : "Zaloguj się";
  portalStatus.style.color = state.sessionActive ? "#6ee7b7" : "#fcd34d";

  pkkCats.textContent =
    state.pkkCategories && state.pkkCategories.length > 0
      ? state.pkkCategories.join(", ")
      : "brak (zaloguj się)";

  quotaEl.textContent = `${state.rateLimitRemaining} / 8`;
  if (state.lastError) {
    msgEl.textContent = state.lastError;
    msgEl.style.color = "#fda4af";
  }
}

chrome.runtime.sendMessage({ type: "GET_STATE" }, renderState);

document.getElementById("save-btn").addEventListener("click", () => {
  const payload = {
    serverUrl: serverUrlInput.value.trim(),
    pairingToken: tokenInput.value.trim(),
    contributeScanning: contributeInput.checked,
    autoConfirm: autoConfirmInput.checked,
  };
  chrome.runtime.sendMessage({ type: "SAVE_SETTINGS", payload }, () => {
    msgEl.style.color = "#6ee7b7";
    msgEl.textContent = "Zapisano! Łączę z serwerem...";
    setTimeout(() => chrome.runtime.sendMessage({ type: "GET_STATE" }, renderState), 900);
  });
});

document.getElementById("portal-btn").addEventListener("click", () => {
  chrome.tabs.create({ url: "https://info-kierowca.pl/login" });
  chrome.runtime.sendMessage({ type: "FORCE_REFRESH" });
});
