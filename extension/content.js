// GoDriving Zero-Trust Content Script on https://info-kierowca.pl/*
//
// Fail-closed DOM automation adapted from info-kierowca-notifier's verified
// booking/reservation.py & booking/transaction.py logic:
//   - Never clicks ambiguous slot rows or wrong WORD centers.
//   - Verifies exact date, time, exam label, and compatible WORD center on the
//     summary dialog BEFORE ever clicking "Potwierdź i przejdź dalej".
//   - Only submits the final confirmation if effective_mode === "auto_confirm".

const EXAM_TYPE_LABELS_PL = {
  Theoretical: "Egzamin teoretyczny",
  Practice: "Egzamin praktyczny",
};

const SUMMARY_BUTTON_TEXT = "Przejdź do podsumowania";
const CONFIRM_SUMMARY_TEXT = "Potwierdź i przejdź dalej";

function normalizeCenter(value) {
  return String(value || "")
    .normalize("NFD")
    .replace(/[\u0300-\u036f]/g, "")
    .replace(/[\/.,\-]/g, " ")
    .toLowerCase()
    .replace(/\s+/g, " ")
    .trim();
}

function extractCenterLabels(text) {
  return String(text || "").match(/\b(?:WORD|MORD|PORD|ZORD|DORD)\b[^,;|\n]{0,48}/gi) || [];
}

function centersCompatible(found, wanted) {
  const a = normalizeCenter(found);
  const b = normalizeCenter(wanted);
  if (!a || !b) return true;
  return a === b || a.startsWith(b + " ") || b.startsWith(a + " ");
}

function centerVerdict(text, wanted) {
  if (!normalizeCenter(wanted)) return "unverifiable";
  const labels = extractCenterLabels(text);
  let verdict = "unknown";
  for (const label of labels) {
    if (centersCompatible(label, wanted)) verdict = "match";
    else return "conflict";
  }
  return verdict;
}

function isVisible(el) {
  if (!el) return false;
  const r = el.getBoundingClientRect();
  const s = getComputedStyle(el);
  return r.width > 0 && r.height > 0 && s.display !== "none" && s.visibility !== "hidden";
}

function cleanText(el) {
  return (el?.innerText || el?.textContent || "").replace(/\s+/g, " ").trim();
}

function sleep(ms) {
  return new Promise((r) => setTimeout(r, ms));
}

async function pollUntil(fn, timeoutMs = 15000, intervalMs = 450) {
  const deadline = Date.now() + timeoutMs;
  while (Date.now() < deadline) {
    try {
      const res = fn();
      if (res) return res;
    } catch {
      // SPA may still be rendering
    }
    await sleep(intervalMs);
  }
  return null;
}

function formatDatePL(isoDate) {
  // Portal accordion headers may use YYYY-MM-DD or DD.MM.YYYY
  const m = /^(\d{4})-(\d{2})-(\d{2})$/.exec(isoDate || "");
  if (!m) return [isoDate];
  return [isoDate, `${m[3]}.${m[2]}.${m[1]}`, `${m[3]}-${m[2]}-${m[1]}`];
}

function expandDateAccordion(isoDate) {
  const variants = formatDatePL(isoDate);
  const headers = document.querySelectorAll('mat-expansion-panel-header[role="button"]');
  const matches = [];
  for (const h of headers) {
    if (h.getAttribute("aria-disabled") === "true") continue;
    const r = h.getBoundingClientRect();
    if (!(r.width > 0 && r.height > 0 && r.right > 0 && r.left < window.innerWidth)) continue;
    const txt = cleanText(h);
    if (variants.some((v) => txt.includes(v))) {
      matches.push(h);
    }
  }
  if (matches.length !== 1) return false;
  const header = matches[0];
  if (header.getAttribute("aria-expanded") !== "true") {
    header.scrollIntoView({ block: "center", inline: "nearest" });
    header.click();
  }
  return true;
}

function selectTargetSlotRow(isoDate, examLabel, timeStr, wantedCenter) {
  const dateVariants = formatDatePL(isoDate);
  const selector =
    'button, a, [role="button"], [role="radio"], [role="row"], input[type="radio"], label, li, tr, section, article, div, span';
  const all = document.querySelectorAll(selector);

  // 1. Find smallest visible date group containing date + examLabel + timeStr.
  const groups = [];
  for (const el of all) {
    if (!isVisible(el)) continue;
    const t = cleanText(el);
    if (!t || t.length > 4000) continue;
    if (!dateVariants.some((d) => t.includes(d))) continue;
    if (!t.includes(examLabel) || !t.includes(timeStr)) continue;
    groups.push(el);
  }
  if (!groups.length) return { ok: false, reason: "date_group_not_found" };

  groups.sort((a, b) => cleanText(a).length - cleanText(b).length);
  const group = groups[0];
  if (centerVerdict(cleanText(group), wantedCenter) === "conflict") {
    return { ok: false, reason: "center_conflict" };
  }

  // 2. Find most specific slot row inside that date group.
  const scoped = [group, ...group.querySelectorAll(selector)];
  const rows = [];
  for (const row of scoped) {
    if (!isVisible(row)) continue;
    const rt = cleanText(row);
    if (!rt || rt.length > 300) continue;
    if (rt.includes(examLabel) && rt.includes(timeStr)) {
      rows.push(row);
    }
  }
  if (!rows.length) return { ok: false, reason: "slot_row_not_found" };

  const leafRows = rows.filter(
    (r, idx) => !rows.some((other, oidx) => oidx !== idx && r.contains(other))
  );
  const target = (leafRows[0] || rows[0]).closest('button, a, [role="button"], [role="radio"], label, li, tr') || leafRows[0] || rows[0];
  target.scrollIntoView({ block: "center", inline: "nearest" });
  target.click();
  return { ok: true, reason: "clicked" };
}

function clickButtonByExactText(label) {
  const buttons = document.querySelectorAll('button, a, [role="button"]');
  const matches = [];
  for (const b of buttons) {
    if (!isVisible(b)) continue;
    if (b.disabled || b.getAttribute("aria-disabled") === "true") continue;
    if (cleanText(b).toLowerCase() === label.toLowerCase()) {
      matches.push(b);
    }
  }
  if (matches.length !== 1) return false;
  matches[0].scrollIntoView({ block: "center", inline: "nearest" });
  matches[0].click();
  return true;
}

function verifySummaryModal(isoDate, timeStr, examLabel, wantedCenter) {
  const dateVariants = formatDatePL(isoDate);
  const dialogs = document.querySelectorAll('[role="dialog"], dialog, [aria-modal="true"], mat-dialog-container');
  for (const dlg of dialogs) {
    if (!isVisible(dlg)) continue;
    const text = cleanText(dlg);
    const hasDate = dateVariants.some((d) => text.includes(d));
    const hasTime = text.includes(timeStr);
    const hasExam = text.includes(examLabel);
    const verdict = centerVerdict(text, wantedCenter);
    if (hasDate && hasTime && hasExam && verdict === "match") {
      return true;
    }
  }
  return false;
}

async function runBookingAutomation(cmd) {
  const examLabel = EXAM_TYPE_LABELS_PL[cmd.exam_type] || "Egzamin praktyczny";

  // Show a non-intrusive floating banner so the user sees what GoDriving is doing.
  showStatusBanner(`GoDriving: szukam terminu ${cmd.word_name} · ${cmd.date} ${cmd.time} (${examLabel})...`);

  // Step 1: Expand target date accordion if already on schedule screen.
  const expanded = await pollUntil(() => expandDateAccordion(cmd.date), 12000);
  if (!expanded) {
    showStatusBanner(
      `GoDriving: wybierz ośrodek ${cmd.word_name} w formularzu — docelowy termin: ${cmd.date} ${cmd.time}.`,
      "#f59e0b"
    );
    return {
      status: "assist_opened",
      detail: `Otwarto /reservation — wybierz ośrodek ${cmd.word_name} i termin ${cmd.date} ${cmd.time}.`,
    };
  }

  // Step 2: Select exact target slot row inside the expanded date group.
  const selected = await pollUntil(() => {
    const r = selectTargetSlotRow(cmd.date, examLabel, cmd.time, cmd.word_name);
    return r.ok ? r : null;
  }, 8000);

  if (!selected) {
    showStatusBanner(
      `GoDriving: nie znaleziono jednoznacznego wiersza ${cmd.date} ${cmd.time} — dokończ ręcznie.`,
      "#f59e0b"
    );
    return {
      status: "assist_opened",
      detail: "Otwarto dzień egzaminu, ale wybór wiersza wymaga ręcznego kliknięcia.",
    };
  }

  // Step 3: Advance to summary modal ("Przejdź do podsumowania").
  await sleep(400);
  const openedSummary = await pollUntil(() => clickButtonByExactText(SUMMARY_BUTTON_TEXT), 6000);
  if (!openedSummary) {
    return {
      status: "assist_opened",
      detail: "Zaznaczono slot — kliknij „Przejdź do podsumowania”.",
    };
  }

  // Step 4: If mode is assist, stop safely on the summary modal!
  if (cmd.effective_mode !== "auto_confirm") {
    showStatusBanner(
      `GoDriving (Asysta): termin ${cmd.date} ${cmd.time} gotowy! Sprawdź podsumowanie i kliknij „Potwierdź”.`,
      "#10b981"
    );
    return {
      status: "assist_opened",
      detail: "Zatrzymano na podsumowaniu (tryb Asysta).",
    };
  }

  // Step 5 (Auto-Confirm): Fail-closed summary verification before clicking final submit!
  const verified = await pollUntil(
    () => verifySummaryModal(cmd.date, cmd.time, examLabel, cmd.word_name),
    6000
  );
  if (!verified) {
    showStatusBanner(
      "GoDriving: podsumowanie nie przeszło ścisłej weryfikacji ośrodka/daty — zatrzymano dla bezpieczeństwa!",
      "#ef4444"
    );
    return {
      status: "assist_opened",
      detail: "Weryfikacja podsumowania niejednoznaczna — zatrzymano przed zatwierdzeniem.",
    };
  }

  const confirmed = clickButtonByExactText(CONFIRM_SUMMARY_TEXT);
  if (!confirmed) {
    return {
      status: "assist_opened",
      detail: "Podsumowanie zweryfikowane, ale przycisk potwierdzenia nie był aktywny.",
    };
  }

  showStatusBanner(
    "GoDriving: ZATWIERDZONO! Dokończ płatność w ciągu 30 minut na info-kierowca.pl/cases.",
    "#10b981"
  );
  return {
    status: "booked",
    detail: "Zatwierdzono rezerwację w portalu — wymagana płatność w ciągu 30 min.",
  };
}

function showStatusBanner(text, color = "#10b981") {
  let bar = document.getElementById("godriving-status-banner");
  if (!bar) {
    bar = document.createElement("div");
    bar.id = "godriving-status-banner";
    bar.style.cssText =
      "position:fixed;bottom:16px;right:16px;z-index:999999;max-width:420px;padding:12px 16px;border-radius:12px;background:#0f172a;color:#f8fafc;font:600 13px/1.4 system-ui,sans-serif;box-shadow:0 12px 30px rgba(0,0,0,.45);border:2px solid " +
      color;
    document.body.appendChild(bar);
  }
  bar.style.borderColor = color;
  bar.textContent = text;
}

chrome.runtime.onMessage.addListener((msg, _sender, sendResponse) => {
  if (msg?.type === "EXECUTE_BOOKING") {
    runBookingAutomation(msg.payload)
      .then(sendResponse)
      .catch((err) => sendResponse({ status: "failed", detail: err.message }));
    return true;
  }
});
