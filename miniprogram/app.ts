// app.ts
import { API_ENDPOINTS } from './config';
import { getOfflineQueueCount, syncOfflineQueue } from './utils/offline';
import { hasPrivacyConsent, initWeChatPrivacyListener } from './utils/privacy';
import { ensureLogin, request } from './utils/request';
import { applyServerUIMode, fetchAndSyncProfiles } from './utils/theme';

let careCodeTimer: number | null = null;

function captureCareCode(options?: WechatMiniprogram.App.LaunchShowOption): void {
  const rawCode = options?.query?.careCode;
  const careCode = typeof rawCode === 'string' ? rawCode.trim() : '';
  if (!careCode) return;

  wx.setStorageSync('pending_care_code', careCode);
  const launchPath = options?.path || '';
  if (launchPath && launchPath !== 'pages/family/index') {
    if (careCodeTimer !== null) {
      clearTimeout(careCodeTimer);
    }
    careCodeTimer = setTimeout(() => {
      careCodeTimer = null;
      if (wx.getStorageSync('pending_care_code') !== careCode) {
        return;
      }
      const pages = getCurrentPages();
      const topRoute = pages.length > 0 ? pages[pages.length - 1].route : '';
      wx.removeStorageSync('pending_care_code');
      if (topRoute === 'pages/family/index') {
        return;
      }
      wx.navigateTo({
        url: `/pages/family/index?careCode=${encodeURIComponent(careCode)}`,
      });
    }, 300) as unknown as number;
  }
}

function trySyncOfflineRecords(): void {
  if (getOfflineQueueCount() <= 0) return;
  syncOfflineQueue()
    .then(({ synced }) => {
      if (synced > 0) {
        wx.showToast({
          title: `已自动上传 ${synced} 条离线记录`,
          icon: 'success',
        });
      }
    })
    .catch(() => {});
}

App<IAppOption>({
  globalData: {
    networkOffline: false,
  },

  onLaunch(options?: WechatMiniprogram.App.LaunchShowOption) {
    initWeChatPrivacyListener();
    captureCareCode(options);

    wx.onNetworkStatusChange((res) => {
      if (!res.isConnected) {
        this.globalData.networkOffline = true;
        if (hasPrivacyConsent()) {
          wx.setStorageSync('network_offline', true);
        }
        return;
      }

      this.globalData.networkOffline = false;
      wx.removeStorageSync('network_offline');

      if (!hasPrivacyConsent()) {
        return;
      }

      if (!wx.getStorageSync('token')) {
        ensureLogin().then((token) => {
          if (token) trySyncOfflineRecords();
        });
      } else {
        trySyncOfflineRecords();
      }
    });

    if (hasPrivacyConsent()) {
      const logs = wx.getStorageSync('logs') || [];
      logs.unshift(Date.now());
      wx.setStorageSync('logs', logs.slice(0, 50));
      this.doLogin();
    }
  },

  onShow(options?: WechatMiniprogram.App.LaunchShowOption) {
    captureCareCode(options);
  },

  doLogin() {
    if (!hasPrivacyConsent()) {
      return;
    }
    ensureLogin()
      .then((token) => {
        if (token) {
          this.globalData.networkOffline = false;
          wx.removeStorageSync('network_offline');

          trySyncOfflineRecords();

          request<{ ui_mode?: string }>({
            url: API_ENDPOINTS.USER_INFO,
            method: 'GET',
            showError: false,
          })
            .then((info) => {
              if (info?.ui_mode) {
                applyServerUIMode(info.ui_mode);
              }
            })
            .catch(() => {});

          fetchAndSyncProfiles().catch(() => {});
          return;
        }

        this.globalData.networkOffline = true;
        wx.setStorageSync('network_offline', true);
        wx.showToast({
          title: '网络不可用，记录将暂存手机',
          icon: 'none',
          duration: 2500,
        });
      })
      .catch(() => {
        this.globalData.networkOffline = true;
        wx.setStorageSync('network_offline', true);
      });
  },
});
