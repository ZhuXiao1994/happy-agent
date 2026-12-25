/* happy · 浏览器通知、标签页标题徽标与柔和提示音（与 Go 侧 OS 通知自动去重） */
import { store } from './state.js';
import { bridge } from './bridge.js';

export function browserNotifyPerm() {
  if (typeof window.Notification === 'undefined') return 'unsupported';
  return window.Notification.permission || 'default';
}

export function isBrowserNotifyReady() {
  return browserNotifyPerm() === 'granted';
}

export function reportWebNotifyReady() {
  bridge.post('/api/notify/client', { ready: isBrowserNotifyReady() }).catch(() => {});
}

export function clearTitleBadge() {
  if (document.title !== store.baseDocTitle) document.title = store.baseDocTitle;
  if (store.activeNotification) {
    try { store.activeNotification.close(); } catch (_) {}
    store.activeNotification = null;
  }
}

export function playSoftChime(kind) {
  try {
    const AC = window.AudioContext || window.webkitAudioContext;
    if (!AC) return;
    const ctx = new AC();
    const now = ctx.currentTime;
    const freqs = kind === 'approval' ? [660, 880] : kind === 'error' ? [440, 330] : [523.25, 659.25];
    freqs.forEach((f, idx) => {
      const osc = ctx.createOscillator();
      const gain = ctx.createGain();
      osc.type = 'sine';
      osc.frequency.setValueAtTime(f, now + idx * 0.11);
      gain.gain.setValueAtTime(0.0001, now + idx * 0.11);
      gain.gain.exponentialRampToValueAtTime(0.06, now + idx * 0.11 + 0.02);
      gain.gain.exponentialRampToValueAtTime(0.0001, now + idx * 0.11 + 0.18);
      osc.connect(gain);
      gain.connect(ctx.destination);
      osc.start(now + idx * 0.11);
      osc.stop(now + idx * 0.11 + 0.2);
    });
    setTimeout(() => { try { ctx.close(); } catch (_) {} }, 500);
  } catch (_) {}
}

export function notifyBrowser(kind, title, body, durationMs = 0, force = false) {
  const cfg = store.appState.notify || { enabled: true, minSeconds: 10, onDone: true, onApproval: true, onError: true, sound: true, channel: 'auto' };
  if (!force) {
    if (!cfg.enabled || cfg.channel === 'off' || cfg.channel === 'os' || cfg.channel === 'flash') return false;
    if (kind === 'done' && (!cfg.onDone || durationMs < (cfg.minSeconds || 0) * 1000)) return false;
    if (kind === 'error' && (!cfg.onError || durationMs < (cfg.minSeconds || 0) * 1000)) return false;
    if (kind === 'approval' && !cfg.onApproval) return false;
    if (!document.hidden) return false;
  }
  if (document.hidden && !force) {
    const prefix = kind === 'approval' ? '(⚠) ' : kind === 'error' ? '(!) ' : '(✓) ';
    document.title = prefix + store.baseDocTitle;
  }
  if (cfg.sound) playSoftChime(kind);
  if (!isBrowserNotifyReady()) return false;
  try {
    const n = new window.Notification(title, {
      body: body || '',
      tag: 'happy-agent-' + kind,
      silent: !cfg.sound,
    });
    store.activeNotification = n;
    n.onclick = () => {
      try { window.focus(); } catch (_) {}
      n.close();
    };
    return true;
  } catch (_) {
    return false;
  }
}

export function initNotifyListeners() {
  document.addEventListener('visibilitychange', () => {
    if (!document.hidden) clearTitleBadge();
  });
  window.addEventListener('focus', clearTitleBadge);
}
