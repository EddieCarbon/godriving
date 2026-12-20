// GoDriving Zero-Trust Browser Extension — Background Service Worker
//
// Security invariant:
// - NEVER reads or transmits Profil Zaufany credentials or info-kierowca.pl cookies.
// - NEVER sends user's PKK number, PESEL, name, or birthDate to the GoDriving backend.
// - Executes info-kierowca.pl API requests directly from the user's browser with
//   credentials: 'include', strips everything except public slot schedules, and
//   performs bookings locally inside the user's own authenticated tab.

const PORTAL_BASE = "https://info-kierowca.pl";
const REFRESH_URL = `${PORTAL_BASE}/bknd/auth/api/v1/jwt/refresh`;
const PKK_PROFILES_URL = `${PORTAL_BASE}/bknd/status/api/v1/pkk/get_profiles`;
const MULTI_SEARCH_URL = `${PORTAL_BASE}/bknd/exam/api/v1/Schedules/user/MultipleCentersExams`;
const RESERVATION_URL = (id) => `${PORTAL_BASE}/bknd/exam/api/v1/Reservations/${encodeURIComponent(id)}`;

const LOCAL_MAX_SEARCHES_PER_HOUR = 8; // Safe margin below portal's 10/h limit
const RATE_WINDOW_MS = 60 * 60 * 1000;
const RESERVATION_VERIFY_DELAYS_MS = [2000, 3000, 5000, 5000, 10000, 10000, 10000];

let ws = null;
let reconnectTimer = null;
let reconnectDelayMs = 2000;

const runtimeState = {
  wsConnected: false,
  nodeId: null,
  sessionActive: false,
  pkkProfiles: [], // [{ pkkNumber, categoryName }] — kept strictly local!
  rateLimitRemaining: LOCAL_MAX_SEARCHES_PER_HOUR,
  rateLimitResetUnix: 0,
  lastRefreshAt: 0,
  lastScanAt: 0,
  lastError: "",
};

const DEFAULT_SETTINGS = {
  serverUrl: "http://localhost:8080",
  pairingToken: "",
  contributeScanning: true,
  autoConfirm: false, // Double opt-in safety: must be enabled here AND in web rule
};

async function getSettings() {
  const stored = await chrome.storage.local.get(["settings", "searchTimestamps"]);
  return {
    settings: { ...DEFAULT_SETTINGS, ...(stored.settings || {}) },
    searchTimestamps: Array.isArray(stored.searchTimestamps) ? stored.searchTimestamps : [],
  };
}

function pruneTimestamps(timestamps) {
  const cutoff = Date.now() - RATE_WINDOW_MS;
  return timestamps.filter((ts) => typeof ts === "number" && ts > cutoff).sort((a, b) => a - b);
}

async function computeLocalQuota() {
  const { searchTimestamps } = await getSettings();
  const recent = pruneTimestamps(searchTimestamps);
  const remaining = Math.max(0, LOCAL_MAX_SEARCHES_PER_HOUR - recent.length);
  const resetUnix =
    remaining === 0 && recent.length > 0
      ? Math.ceil((recent[0] + RATE_WINDOW_MS + 10000) / 1000)
      : runtimeState.rateLimitResetUnix;
  return { recent, remaining, resetUnix };
}

async function recordLocalSearch() {
  const { searchTimestamps } = await getSettings();
  const recent = pruneTimestamps(searchTimestamps);
  recent.push(Date.now());
  await chrome.storage.local.set({ searchTimestamps: recent.slice(-LOCAL_MAX_SEARCHES_PER_HOUR) });
}

function parseHeaderNumber(headers, name) {
  const raw = headers.get(name);
  if (!raw) return null;
  const val = Number(raw);
  return Number.isFinite(val) ? val : null;
}

function parseRateLimitHeaders(headers) {
  const remaining = parseHeaderNumber(headers, "x-ratelimit-remaining");
  let reset = parseHeaderNumber(headers, "x-ratelimit-reset");
  if (reset && reset > 10_000_000_000) reset = Math.floor(reset / 1000);
  const retryAfter = parseHeaderNumber(headers, "Retry-After");
  if (retryAfter !== null) {
    const candidate = Math.ceil(Date.now() / 1000 + retryAfter + 5);
    reset = Math.max(reset || 0, candidate);
  }
  return { remaining, resetUnix: reset || 0 };
}

// --- 1. Portal Session Refresh & Local PKK Discovery ---

async function refreshPortalSession() {
  try {
    const resp = await fetch(REFRESH_URL, {
      method: "GET",
      credentials: "include",
      headers: { Accept: "application/json, text/plain, */*" },
    });
    runtimeState.lastRefreshAt = Date.now();

    if (resp.status === 204 || resp.status === 200) {
      runtimeState.sessionActive = true;
      runtimeState.lastError = "";
      if (runtimeState.pkkProfiles.length === 0) {
        await fetchLocalPkkProfiles();
      }
      sendHeartbeat();
      return true;
    }

    if ([401, 403, 404, 500].includes(resp.status)) {
      const wasActive = runtimeState.sessionActive;
      runtimeState.sessionActive = false;
      runtimeState.lastError = "Sesja info-kierowca.pl wygasła — zaloguj się ponownie.";
      sendHeartbeat();
      if (wasActive) {
        chrome.notifications.create({
          type: "basic",
          iconUrl: "data:image/svg+xml,<svg xmlns='http://www.w3.org/2000/svg' viewBox='0 0 64 64'><rect width='64' height='64' rx='12' fill='%2310b981'/><text x='50%25' y='56%25' text-anchor='middle' font-size='34'>🚗</text></svg>",
          title: "GoDriving: Sesja wygasła",
          message: "Zaloguj się ponownie na info-kierowca.pl (sesja trwa ~60 min).",
        });
      }
      return false;
    }
    return runtimeState.sessionActive;
  } catch (err) {
    runtimeState.lastError = `Błąd połączenia z info-kierowca.pl: ${err.message}`;
    return false;
  }
}

async function fetchLocalPkkProfiles() {
  try {
    const resp = await fetch(PKK_PROFILES_URL, {
      method: "GET",
      credentials: "include",
      headers: { Accept: "application/json" },
    });
    if (!resp.ok) return;
    const raw = await resp.json();
    if (!Array.isArray(raw)) return;
    // Keep ONLY pkkNumber and categoryName locally (discard PESEL/name/birthDate).
    runtimeState.pkkProfiles = raw
      .filter((p) => p && p.pkkNumber && p.categoryName)
      .map((p) => ({ pkkNumber: String(p.pkkNumber), categoryName: String(p.categoryName) }));
  } catch {
    // Best-effort; user may still have an active session.
  }
}

function pickPkkForCategory(category) {
  const exact = runtimeState.pkkProfiles.find(
    (p) => p.categoryName.toUpperCase() === String(category || "").toUpperCase()
  );
  return exact || runtimeState.pkkProfiles[0] || null;
}

// --- 2. WebSocket Connection to GoDriving Backend ---

function buildWsUrl(serverUrl, token) {
  const base = String(serverUrl || "").trim().replace(/\/+$/, "");
  const wsBase = base.replace(/^http:\/\//i, "ws://").replace(/^https:\/\//i, "wss://");
  return `${wsBase}/ws/extension?token=${encodeURIComponent(token)}`;
}

async function connectWebSocket() {
  if (reconnectTimer) {
    clearTimeout(reconnectTimer);
    reconnectTimer = null;
  }
  const { settings } = await getSettings();
  if (!settings.pairingToken || !settings.serverUrl) {
    runtimeState.wsConnected = false;
    return;
  }
  if (ws && (ws.readyState === WebSocket.OPEN || ws.readyState === WebSocket.CONNECTING)) {
    return;
  }

  try {
    ws = new WebSocket(buildWsUrl(settings.serverUrl, settings.pairingToken));
  } catch (err) {
    runtimeState.lastError = `Zły adres serwera: ${err.message}`;
    scheduleReconnect();
    return;
  }

  ws.onopen = async () => {
    runtimeState.wsConnected = true;
    runtimeState.lastError = "";
    reconnectDelayMs = 2000;
    await refreshPortalSession();
    sendHeartbeat("hello");
  };

  ws.onmessage = async (event) => {
    let msg;
    try {
      msg = JSON.parse(event.data);
    } catch {
      return;
    }
    if (msg.type === "welcome") {
      runtimeState.nodeId = msg.payload?.node_id || null;
    } else if (msg.type === "scan_job") {
      await executeScanJob(msg.payload);
    } else if (msg.type === "book_slot") {
      await executeBookSlot(msg.payload);
    }
  };

  ws.onclose = () => {
    runtimeState.wsConnected = false;
    ws = null;
    scheduleReconnect();
  };

  ws.onerror = () => {
    runtimeState.wsConnected = false;
  };
}

function scheduleReconnect() {
  if (reconnectTimer) return;
  reconnectTimer = setTimeout(() => {
    reconnectTimer = null;
    connectWebSocket();
  }, reconnectDelayMs);
  reconnectDelayMs = Math.min(reconnectDelayMs * 2, 60000);
}

function wsSend(type, payload) {
  if (!ws || ws.readyState !== WebSocket.OPEN) return false;
  ws.send(JSON.stringify({ type, payload }));
  return true;
}

async function sendHeartbeat(type = "heartbeat") {
  const { settings } = await getSettings();
  const quota = await computeLocalQuota();
  const primaryCategory = runtimeState.pkkProfiles[0]?.categoryName || "B";
  runtimeState.rateLimitRemaining = Math.min(runtimeState.rateLimitRemaining, quota.remaining);
  runtimeState.rateLimitResetUnix = Math.max(runtimeState.rateLimitResetUnix, quota.resetUnix);

  wsSend(type, {
    version: "0.1.0",
    category: primaryCategory,
    contribute_scanning: Boolean(settings.contributeScanning),
    session_active: runtimeState.sessionActive,
    auto_confirm_enabled: Boolean(settings.autoConfirm),
    rate_limit_remaining: quota.remaining,
    rate_limit_reset_unix: runtimeState.rateLimitResetUnix,
  });
}

// --- 3. Crowdsourced Scan Job Execution (MultipleCentersExams) ---

function parseMultiCenterResponse(results) {
  if (!Array.isArray(results)) return [];
  const slots = [];
  for (const word of results) {
    const orgId = Number(word?.wordId);
    const wordName = String(word?.wordName || "");
    const exams = Array.isArray(word?.examCollectionForDay) ? word.examCollectionForDay : [];
    for (const exam of exams) {
      const examType = exam?.examType;
      let dt = null;
      let places = 0;
      let examId = "";
      if (examType === "Theoretical") {
        dt = exam.theoryDateTime;
        places = Number(exam.placeTheoryAmount || 0);
        examId = String(exam.theoryId || "");
      } else if (examType === "Practice") {
        dt = exam.practiceDateTime;
        places = Number(exam.placePracticeAmount || 0);
        examId = String(exam.practiceId || "");
      } else {
        continue;
      }
      if (dt && places > 0 && orgId > 0) {
        slots.push({
          organization_id: orgId,
          word_name: wordName,
          exam_type: examType,
          exam_id: examId,
          datetime: String(dt),
          places,
        });
      }
    }
  }
  return slots;
}

async function executeScanJob(job) {
  const { settings } = await getSettings();
  if (!settings.contributeScanning || !job || !Array.isArray(job.organization_ids)) return;

  const quota = await computeLocalQuota();
  if (quota.remaining <= 0) {
    wsSend("scan_result", {
      job_id: job.job_id,
      category: job.category,
      organization_ids: job.organization_ids,
      http_status: 429,
      rate_limit_remaining: 0,
      rate_limit_reset_unix: quota.resetUnix,
      error: "local_quota_guard",
      slots: [],
    });
    return;
  }

  const pkk = pickPkkForCategory(job.category);
  if (!pkk) {
    await fetchLocalPkkProfiles();
  }
  const resolvedPkk = pickPkkForCategory(job.category);
  if (!resolvedPkk) {
    return;
  }

  try {
    const resp = await fetch(MULTI_SEARCH_URL, {
      method: "POST",
      credentials: "include",
      headers: {
        "Content-Type": "application/json",
        Accept: "application/json, text/plain, */*",
      },
      body: JSON.stringify({
        startDate: job.start_date,
        organizationId: job.organization_ids.slice(0, 5),
        category: job.category,
        profileNumber: resolvedPkk.pkkNumber,
        profileType: "Pkk",
      }),
    });

    const rl = parseRateLimitHeaders(resp.headers);
    if (rl.resetUnix) runtimeState.rateLimitResetUnix = rl.resetUnix;

    if (resp.status === 200) {
      await recordLocalSearch();
      runtimeState.lastScanAt = Date.now();
      const updatedQuota = await computeLocalQuota();
      const effectiveRemaining =
        rl.remaining !== null ? Math.min(rl.remaining, updatedQuota.remaining) : updatedQuota.remaining;
      runtimeState.rateLimitRemaining = effectiveRemaining;

      const body = await resp.json();
      const slots = parseMultiCenterResponse(body);

      wsSend("scan_result", {
        job_id: job.job_id,
        category: job.category,
        organization_ids: job.organization_ids,
        http_status: 200,
        rate_limit_remaining: effectiveRemaining,
        rate_limit_reset_unix: runtimeState.rateLimitResetUnix,
        slots,
      });
      return;
    }

    if ([401, 403, 500].includes(resp.status)) {
      runtimeState.sessionActive = false;
    }
    if (resp.status === 429) {
      runtimeState.rateLimitRemaining = 0;
    }

    wsSend("scan_result", {
      job_id: job.job_id,
      category: job.category,
      organization_ids: job.organization_ids,
      http_status: resp.status,
      rate_limit_remaining: resp.status === 429 ? 0 : runtimeState.rateLimitRemaining,
      rate_limit_reset_unix: runtimeState.rateLimitResetUnix,
      error: `portal_http_${resp.status}`,
      slots: [],
    });
  } catch (err) {
    wsSend("scan_result", {
      job_id: job.job_id,
      category: job.category,
      organization_ids: job.organization_ids,
      http_status: 0,
      rate_limit_remaining: runtimeState.rateLimitRemaining,
      rate_limit_reset_unix: runtimeState.rateLimitResetUnix,
      error: err.message,
      slots: [],
    });
  }
}

// --- 4. Exclusive Local Booking Execution (from Fair Dispatch Queue) ---

async function verifyReservationSettled(reservationId) {
  if (!reservationId) return { state: "unverified", reason: "" };
  let seenActive = false;
  for (const delayMs of RESERVATION_VERIFY_DELAYS_MS) {
    await new Promise((r) => setTimeout(r, delayMs));
    try {
      const resp = await fetch(RESERVATION_URL(reservationId), {
        method: "GET",
        credentials: "include",
        headers: { Accept: "application/json" },
      });
      if (!resp.ok) continue;
      const data = await resp.json();
      const status = String(data?.status || "");
      const reason = String(data?.cancellationReason || "");
      if (reason || /cancel|anul|reject|odrzu|expir|wygas/i.test(status)) {
        return { state: "cancelled", reason: reason || status };
      }
      if (status || data?.statusEnum !== undefined) {
        seenActive = true;
      }
    } catch {
      // keep polling through the full ~45s verification window
    }
  }
  return { state: seenActive ? "active" : "unverified", reason: "" };
}

async function executeBookSlot(cmd) {
  const { settings } = await getSettings();

  // Fast pre-flight session check so expired sessions cascade immediately to next FIFO user.
  const okSession = await refreshPortalSession();
  if (!okSession) {
    wsSend("book_result", {
      claim_id: cmd.claim_id,
      slot_key: cmd.slot_key,
      status: "auth_expired",
      detail: "Sesja info-kierowca.pl wygasła — przekazano termin kolejnej osobie w kolejce.",
    });
    return;
  }

  const effectiveMode =
    cmd.booking_mode === "auto_confirm" && settings.autoConfirm ? "auto_confirm" : "assist";

  chrome.notifications.create({
    type: "basic",
    iconUrl: "data:image/svg+xml,<svg xmlns='http://www.w3.org/2000/svg' viewBox='0 0 64 64'><rect width='64' height='64' rx='12' fill='%2310b981'/><text x='50%25' y='56%25' text-anchor='middle' font-size='34'>⚡</text></svg>",
    title: `Znaleziono termin: ${cmd.word_name}`,
    message: `${cmd.date} ${cmd.time} — otwieram info-kierowca.pl (${effectiveMode === "auto_confirm" ? "auto-rezerwacja" : "asysta"})`,
  });

  // Open dedicated reservation tab and delegate fail-closed DOM automation to content.js.
  const tab = await chrome.tabs.create({ url: `${PORTAL_BASE}/reservation`, active: true });

  // Wait for tab load completion (max 20s) then send command to content script.
  await new Promise((resolve) => {
    const timeout = setTimeout(() => {
      chrome.tabs.onUpdated.removeListener(listener);
      resolve();
    }, 20000);
    function listener(tabId, info) {
      if (tabId === tab.id && info.status === "complete") {
        clearTimeout(timeout);
        chrome.tabs.onUpdated.removeListener(listener);
        resolve();
      }
    }
    chrome.tabs.onUpdated.addListener(listener);
  });

  // Give Angular SPA a brief moment to hydrate.
  await new Promise((r) => setTimeout(r, 1200));

  try {
    const result = await chrome.tabs.sendMessage(tab.id, {
      type: "EXECUTE_BOOKING",
      payload: { ...cmd, effective_mode: effectiveMode },
    });

    if (result?.status === "booked" && result.reservation_id) {
      const settled = await verifyReservationSettled(result.reservation_id);
      if (settled.state === "cancelled") {
        wsSend("book_result", {
          claim_id: cmd.claim_id,
          slot_key: cmd.slot_key,
          status: "slot_lost",
          reservation_id: result.reservation_id,
          detail: `Portal anulował rezerwację po utworzeniu: ${settled.reason}`,
        });
        return;
      }
    }

    wsSend("book_result", {
      claim_id: cmd.claim_id,
      slot_key: cmd.slot_key,
      status: result?.status || "assist_opened",
      reservation_id: result?.reservation_id || "",
      detail: result?.detail || "Otwarto formularz rezerwacji na info-kierowca.pl",
    });
  } catch (err) {
    wsSend("book_result", {
      claim_id: cmd.claim_id,
      slot_key: cmd.slot_key,
      status: "assist_opened",
      detail: `Otwarto kartę portalu (dokończ ręcznie): ${err.message}`,
    });
  }
}

// --- 5. MV3 Lifecycle, Alarms & Popup IPC ---

chrome.alarms.create("ws-keepalive", { periodInMinutes: 1 });
chrome.alarms.create("jwt-refresh", { periodInMinutes: 8 });

chrome.alarms.onAlarm.addListener(async (alarm) => {
  if (alarm.name === "ws-keepalive") {
    if (!ws || ws.readyState !== WebSocket.OPEN) {
      await connectWebSocket();
    } else {
      await sendHeartbeat();
    }
  } else if (alarm.name === "jwt-refresh") {
    await refreshPortalSession();
  }
});

chrome.runtime.onMessage.addListener((msg, _sender, sendResponse) => {
  if (msg?.type === "GET_STATE") {
    (async () => {
      const { settings } = await getSettings();
      const quota = await computeLocalQuota();
      sendResponse({
        settings,
        state: {
          ...runtimeState,
          rateLimitRemaining: quota.remaining,
          pkkCategories: runtimeState.pkkProfiles.map((p) => p.categoryName),
        },
      });
    })();
    return true;
  }

  if (msg?.type === "SAVE_SETTINGS") {
    (async () => {
      await chrome.storage.local.set({ settings: msg.payload });
      if (ws) {
        try {
          ws.close();
        } catch {}
        ws = null;
      }
      await connectWebSocket();
      sendResponse({ ok: true });
    })();
    return true;
  }

  if (msg?.type === "FORCE_REFRESH") {
    (async () => {
      const ok = await refreshPortalSession();
      await connectWebSocket();
      sendResponse({ ok });
    })();
    return true;
  }
});

// Boot immediately when service worker wakes up.
connectWebSocket();
