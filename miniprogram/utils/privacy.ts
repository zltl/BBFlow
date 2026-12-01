export const PRIVACY_VERSION = '2026-11-23';
export const PRIVACY_STORAGE_KEY = 'privacy_consent_v1';
export const USER_AGREEMENT_URL = '/pages/legal/user-agreement/index';
export const PRIVACY_POLICY_URL = '/pages/legal/privacy-policy/index';

export interface PrivacyConsentRecord {
  agreed: boolean;
  version: string;
  agreedAt: number;
}

export interface PrivacyModalOpenOptions {
  reason?: string;
  isWxPrivacy?: boolean;
}

export interface PrivacyModalHost {
  openPrivacyModal(options: PrivacyModalOpenOptions): void;
  closePrivacyModal(): void;
}

type WxPrivacyResolveEvent = 'agree' | 'disagree' | 'exposureAuthorization';
type WxPrivacyResolve = (res: { buttonId?: string; event: WxPrivacyResolveEvent }) => void;

interface ModalHostEntry {
  host: PrivacyModalHost;
  route: string;
}

const modalHosts: ModalHostEntry[] = [];
const pendingWxResolvers: WxPrivacyResolve[] = [];
const pendingAppResolvers: Array<(agreed: boolean) => void> = [];

let dismissedThisSession = false;
let wxListenerRegistered = false;

function getTopPageRoute(): string {
  try {
    const pages = getCurrentPages();
    if (pages && pages.length > 0) {
      return String(pages[pages.length - 1].route || '');
    }
  } catch {
    // ignore when getCurrentPages is unavailable
  }
  return '';
}

function getActivePrivacyModal(): PrivacyModalHost | null {
  if (modalHosts.length === 0) return null;
  const topRoute = getTopPageRoute();
  if (topRoute) {
    for (let i = modalHosts.length - 1; i >= 0; i--) {
      if (modalHosts[i].route === topRoute) {
        return modalHosts[i].host;
      }
    }
  }
  return modalHosts[modalHosts.length - 1].host;
}

export function getPrivacyConsentRecord(): PrivacyConsentRecord | null {
  try {
    const raw = wx.getStorageSync(PRIVACY_STORAGE_KEY);
    if (raw && typeof raw === 'object' && typeof raw.agreed === 'boolean') {
      return {
        agreed: Boolean(raw.agreed),
        version: String(raw.version || ''),
        agreedAt: Number(raw.agreedAt || 0),
      };
    }
  } catch {
    // ignore storage errors
  }
  return null;
}

export function hasPrivacyConsent(): boolean {
  const record = getPrivacyConsentRecord();
  return !!record && record.agreed === true && record.version === PRIVACY_VERSION;
}

export function grantPrivacyConsent(): void {
  dismissedThisSession = false;
  const record: PrivacyConsentRecord = {
    agreed: true,
    version: PRIVACY_VERSION,
    agreedAt: Date.now(),
  };
  try {
    wx.setStorageSync(PRIVACY_STORAGE_KEY, record);
    wx.setStorageSync('has_shown_guide', true);
  } catch {
    // ignore storage errors
  }

  while (pendingAppResolvers.length > 0) {
    const resolve = pendingAppResolvers.shift();
    try {
      resolve?.(true);
    } catch {
      // ignore
    }
  }
}

export function revokePrivacyConsent(): void {
  dismissedThisSession = false;
  const keysToRemove = [
    PRIVACY_STORAGE_KEY,
    'token',
    'openid',
    'active_profile',
    'cached_profiles_bundle',
    'network_offline',
  ];
  for (const key of keysToRemove) {
    try {
      wx.removeStorageSync(key);
    } catch {
      // ignore storage errors
    }
  }
}

export function hasDismissedPrivacyThisSession(): boolean {
  return dismissedThisSession;
}

export function markPrivacyDismissedThisSession(): void {
  dismissedThisSession = true;
}

export function openUserAgreement(): void {
  wx.navigateTo({ url: USER_AGREEMENT_URL });
}

export function openPrivacyPolicy(): void {
  wx.navigateTo({ url: PRIVACY_POLICY_URL });
}

export function openWeChatPrivacyContract(): void {
  const wxAny = wx as any;
  if (typeof wxAny.openPrivacyContract === 'function') {
    wxAny.openPrivacyContract({
      fail: () => openPrivacyPolicy(),
    });
    return;
  }
  openPrivacyPolicy();
}

export function registerPrivacyModal(instance: PrivacyModalHost, route?: string): void {
  const resolvedRoute = route !== undefined ? route : getTopPageRoute();
  for (let i = modalHosts.length - 1; i >= 0; i--) {
    if (modalHosts[i].host === instance) {
      modalHosts.splice(i, 1);
    }
  }
  modalHosts.push({ host: instance, route: resolvedRoute });
}

export function unregisterPrivacyModal(instance: PrivacyModalHost): void {
  for (let i = modalHosts.length - 1; i >= 0; i--) {
    if (modalHosts[i].host === instance) {
      modalHosts.splice(i, 1);
    }
  }
}

export function initWeChatPrivacyListener(): void {
  if (wxListenerRegistered) return;
  const wxAny = wx as any;
  if (typeof wxAny.onNeedPrivacyAuthorization !== 'function') {
    return;
  }
  wxListenerRegistered = true;

  wxAny.onNeedPrivacyAuthorization((resolve: WxPrivacyResolve, _eventInfo?: unknown) => {
    const host = getActivePrivacyModal();
    if (!host) {
      wx.showModal({
        title: '隐私授权提示',
        content: '使用该功能前，请先阅读并同意《用户服务协议》和《隐私政策》。',
        confirmText: '查看隐私政策',
        cancelText: '取消',
        success: (res) => {
          if (res.confirm) {
            openPrivacyPolicy();
          }
        },
      });
      try {
        resolve({ event: 'disagree' });
      } catch {
        // ignore
      }
      return;
    }

    pendingWxResolvers.push(resolve);
    host.openPrivacyModal({
      reason: '使用该功能需要您的隐私授权，请阅读以下协议与隐私保护说明',
      isWxPrivacy: true,
    });
  });
}

export function notifyPrivacyExposure(): void {
  for (const resolve of pendingWxResolvers) {
    try {
      resolve({ event: 'exposureAuthorization' });
    } catch {
      // ignore
    }
  }
}

export function completePrivacyAgree(buttonId = 'agree-btn'): void {
  grantPrivacyConsent();

  while (pendingWxResolvers.length > 0) {
    const resolve = pendingWxResolvers.shift();
    try {
      resolve?.({ buttonId, event: 'agree' });
    } catch {
      // ignore
    }
  }

  for (const entry of modalHosts) {
    try {
      entry.host.closePrivacyModal();
    } catch {
      // ignore
    }
  }

  try {
    const app = getApp<IAppOption>();
    if (app && typeof app.doLogin === 'function') {
      app.doLogin();
    }
  } catch {
    // ignore
  }
}

export function completePrivacyDisagree(): void {
  markPrivacyDismissedThisSession();

  while (pendingWxResolvers.length > 0) {
    const resolve = pendingWxResolvers.shift();
    try {
      resolve?.({ event: 'disagree' });
    } catch {
      // ignore
    }
  }

  while (pendingAppResolvers.length > 0) {
    const resolve = pendingAppResolvers.shift();
    try {
      resolve?.(false);
    } catch {
      // ignore
    }
  }

  for (const entry of modalHosts) {
    try {
      entry.host.closePrivacyModal();
    } catch {
      // ignore
    }
  }
}

export function requestPrivacyConsent(reason?: string): Promise<boolean> {
  if (hasPrivacyConsent()) {
    return Promise.resolve(true);
  }

  const host = getActivePrivacyModal();
  if (host) {
    return new Promise<boolean>((resolve) => {
      pendingAppResolvers.push(resolve);
      host.openPrivacyModal({ reason, isWxPrivacy: false });
    });
  }

  return new Promise<boolean>((resolve) => {
    wx.showModal({
      title: '用户服务协议与隐私保护提示',
      content: `${reason ? `进行「${reason}」前，` : ''}请阅读并同意《用户服务协议》和《隐私政策》。我们仅在您同意并主动操作后收集必要信息。`,
      confirmText: '同意并继续',
      cancelText: '暂不同意',
      success: (res) => {
        if (res.confirm) {
          completePrivacyAgree('agree-btn');
          resolve(true);
        } else {
          completePrivacyDisagree();
          resolve(false);
        }
      },
      fail: () => {
        completePrivacyDisagree();
        resolve(false);
      },
    });
  });
}
