// Privacy-safe lightweight product telemetry for CK Arduino Studio.
// NEVER collects source code, serial output, credentials, or invasive device fingerprints.
// Respects explicit user opt-out in localStorage ('ck_analytics_optout' === '1').

const OPT_OUT_KEY = 'ck_analytics_optout';
const SESSION_KEY = 'ck_analytics_sid';
const VISITOR_KEY = 'ck_analytics_vid';
const UTM_KEY = 'ck_analytics_utm';
const ENDPOINT = '/v1/telemetry';

function randId(prefix) {
  try {
    const arr = new Uint8Array(12);
    crypto.getRandomValues(arr);
    return prefix + Array.from(arr, (b) => b.toString(16).padStart(2, '0')).join('');
  } catch {
    return prefix + Date.now().toString(36) + Math.random().toString(36).slice(2, 10);
  }
}

export function isTelemetryOptedOut() {
  try {
    return localStorage.getItem(OPT_OUT_KEY) === '1';
  } catch {
    return false;
  }
}

export function setTelemetryOptOut(optOut) {
  try {
    if (optOut) {
      localStorage.setItem(OPT_OUT_KEY, '1');
      localStorage.removeItem(VISITOR_KEY);
    } else {
      localStorage.removeItem(OPT_OUT_KEY);
    }
  } catch {}
}

function getStoredVisitorId() {
  try {
    const v = (localStorage.getItem(VISITOR_KEY) || '').trim();
    if (/^vid_[a-zA-Z0-9_-]{12,60}$/.test(v)) return v;
  } catch {}
  return '';
}

function saveVisitorId(vid) {
  if (!vid || isTelemetryOptedOut()) return;
  const v = String(vid).trim();
  if (!/^vid_[a-zA-Z0-9_-]{12,60}$/.test(v)) return;
  try {
    localStorage.setItem(VISITOR_KEY, v);
  } catch {}
}

function getSessionId() {
  try {
    let sid = sessionStorage.getItem(SESSION_KEY);
    if (!sid || sid.length < 16) {
      sid = randId('ses_');
      sessionStorage.setItem(SESSION_KEY, sid);
    }
    return sid;
  } catch {
    return randId('ses_');
  }
}

function captureAttribution() {
  const params = new URLSearchParams(window.location.search || '');
  const fresh = {
    utm_source: (params.get('utm_source') || '').trim().slice(0, 64),
    utm_medium: (params.get('utm_medium') || '').trim().slice(0, 64),
    utm_campaign: (params.get('utm_campaign') || '').trim().slice(0, 80),
    utm_content: (params.get('utm_content') || '').trim().slice(0, 80),
    referrer: '',
  };
  try {
    if (document.referrer) {
      const u = new URL(document.referrer);
      if (u.hostname && u.hostname !== window.location.hostname) {
        fresh.referrer = u.origin;
      }
    }
  } catch {}

  try {
    const prevRaw = sessionStorage.getItem(UTM_KEY);
    if (prevRaw && !fresh.utm_source && !fresh.referrer) {
      return JSON.parse(prevRaw);
    }
    sessionStorage.setItem(UTM_KEY, JSON.stringify(fresh));
  } catch {}
  return fresh;
}

const attribution = captureAttribution();
const sessionId = getSessionId();
const supportsWebSerial = typeof navigator !== 'undefined' && 'serial' in navigator;
const supportsWebUSB = typeof navigator !== 'undefined' && 'usb' in navigator;

let queue = [];
let flushTimer = null;
let codeEditTracked = false;
let lastPingAt = Date.now();
let started = false;

function buildPayload(events) {
  const payload = {
    session_id: sessionId,
    utm_source: attribution.utm_source || '',
    utm_medium: attribution.utm_medium || '',
    utm_campaign: attribution.utm_campaign || '',
    utm_content: attribution.utm_content || '',
    referrer: attribution.referrer || '',
    supports_webserial: supportsWebSerial,
    supports_webusb: supportsWebUSB,
    events,
  };
  const storedVid = getStoredVisitorId();
  if (storedVid) payload.client_vid = storedVid;
  return JSON.stringify(payload);
}

export function flushTelemetry(useBeacon = false) {
  if (flushTimer) {
    clearTimeout(flushTimer);
    flushTimer = null;
  }
  if (!queue.length || isTelemetryOptedOut()) {
    queue = [];
    return;
  }
  const batch = queue.splice(0, 25);
  const body = buildPayload(batch);
  try {
    if (useBeacon) {
      if (typeof navigator.sendBeacon === 'function') {
        const blob = new Blob([body], { type: 'application/json' });
        navigator.sendBeacon(ENDPOINT, blob);
        return;
      }
      fetch(ENDPOINT, {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body,
        credentials: 'same-origin',
        keepalive: true,
      }).catch(() => {});
      return;
    }
    // Regular in-page telemetry avoids keepalive:true so Chromium does not emit spurious
    // net::ERR_ABORTED on 204 No Content responses during normal browsing.
    fetch(ENDPOINT, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body,
      credentials: 'same-origin',
    }).then((res) => {
      const serverVid = res?.headers?.get('X-ACBE-Vid');
      if (serverVid) saveVisitorId(serverVid);
      return res?.text?.().catch(() => {});
    }).catch(() => {});
  } catch {}
}

export function trackEvent(eventName, opts = {}) {
  if (!eventName || isTelemetryOptedOut()) return;
  const item = {
    event_id: randId('ev_'),
    event_name: String(eventName),
  };
  if (opts.boardFqbn) item.board_fqbn = String(opts.boardFqbn).slice(0, 80);
  if (opts.coreVersion) item.core_version = String(opts.coreVersion).slice(0, 32);
  if (opts.jobId) item.job_id = String(opts.jobId).slice(0, 64);
  if (typeof opts.durationDeltaSec === 'number' && opts.durationDeltaSec > 0) {
    item.duration_delta_sec = Math.min(1800, Math.round(opts.durationDeltaSec));
  }
  if (opts.meta && typeof opts.meta === 'object') {
    item.meta = opts.meta;
  }
  queue.push(item);
  if (queue.length >= 8 || eventName === 'flash_succeeded' || eventName === 'flash_failed' || eventName === 'device_connect') {
    flushTelemetry(false);
  } else if (!flushTimer) {
    flushTimer = setTimeout(() => flushTelemetry(false), 2500);
  }
}

export function trackCodeEditOnce(boardFqbn, coreVersion) {
  if (codeEditTracked) return;
  codeEditTracked = true;
  trackEvent('code_edit', { boardFqbn, coreVersion });
}

export function normalizeClientErrorCode(err) {
  const name = String(err?.name || '').toLowerCase();
  const msg = String(err?.message || err || '').toLowerCase();
  if (name === 'notfounderror') return 'user_cancelled';
  if (name === 'securityerror' || msg.includes('permission') || msg.includes('access denied')) return 'permission_denied';
  if (name === 'networkerror' || msg.includes('failed to open') || msg.includes('busy') || msg.includes('claimed')) return 'port_busy_or_open_failed';
  if (msg.includes('not supported') || msg.includes('不支持') || msg.includes('ios') || msg.includes('iphone')) return 'browser_unsupported';
  if (msg.includes('sync') || msg.includes('timeout') || msg.includes('超时') || msg.includes('握手')) return 'sync_timeout';
  if (msg.includes('已取消')) return 'user_cancelled';
  if (msg.includes('芯片不匹配')) return 'chip_mismatch';
  if (msg.includes('读回校验失败')) return 'verify_failed';
  if (msg.includes('stk500v2')) return 'protocol_error';
  return name ? name.slice(0, 40) : 'other_error';
}

export function initTelemetry() {
  if (started) return;
  started = true;
  trackEvent('page_view');

  // Wire privacy notice dialog if present in DOM
  const btn = document.getElementById('privacyBtn');
  const dlg = document.getElementById('privacyDialog');
  const closeBtn = document.getElementById('privacyCloseBtn');
  const toggleChk = document.getElementById('telemetryOptOutChk');
  const statusLbl = document.getElementById('telemetryOptStatus');
  const syncOptUI = () => {
    const out = isTelemetryOptedOut();
    if (toggleChk) toggleChk.checked = !out;
    if (statusLbl) statusLbl.textContent = out ? '已关闭匿名体验统计' : '已开启匿名体验统计（不收集源码与串口数据）';
  };
  if (btn && dlg) {
    syncOptUI();
    btn.addEventListener('click', () => {
      syncOptUI();
      if (typeof dlg.showModal === 'function') dlg.showModal();
    });
    closeBtn?.addEventListener('click', () => dlg.close());
    toggleChk?.addEventListener('change', () => {
      setTelemetryOptOut(!toggleChk.checked);
      syncOptUI();
    });
  }

  // Heartbeat every 30s while tab is visible to measure truthful active session duration
  setInterval(() => {
    if (document.visibilityState !== 'visible' || isTelemetryOptedOut()) return;
    const now = Date.now();
    const delta = Math.round((now - lastPingAt) / 1000);
    lastPingAt = now;
    if (delta >= 5 && delta <= 120) {
      trackEvent('session_ping', { durationDeltaSec: delta });
    }
  }, 30000);

  document.addEventListener('visibilitychange', () => {
    if (document.visibilityState === 'hidden') {
      const delta = Math.round((Date.now() - lastPingAt) / 1000);
      lastPingAt = Date.now();
      if (delta >= 2 && delta <= 120) {
        trackEvent('session_ping', { durationDeltaSec: delta });
      }
      flushTelemetry(true);
    } else {
      lastPingAt = Date.now();
    }
  });
  window.addEventListener('pagehide', () => flushTelemetry(true));
}
