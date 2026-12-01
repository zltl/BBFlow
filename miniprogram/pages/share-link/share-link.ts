import { API_BASE_ORIGIN, API_ENDPOINTS } from '../../config';
import { hasPrivacyConsent, requestPrivacyConsent } from '../../utils/privacy';
import { ensureLogin, request } from '../../utils/request';
import {
  fetchAndSyncProfiles,
  getActiveProfile,
  getActiveProfileId,
  getCachedProfilesBundle,
  isElderMode,
  ProfileItem,
  setActiveProfile,
} from '../../utils/theme';

Page({
  data: {
    elderMode: false,
    privacyConsented: false,
    activeProfileName: '本人',
    activeProfileId: 0,
    timeRange: '30', // '7', '30', 'all'
    shareFutureData: true,
    remark: '',
    shareLink: '',
    httpLink: '',
    generatedRemark: '',
    generatedShareFuture: true,
    isLoading: false,
  },

  async onShow() {
    const consented = hasPrivacyConsent();
    this.setData({
      elderMode: isElderMode(),
      privacyConsented: consented,
    });
    if (consented) {
      await this.syncProfile();
    }
  },

  async onRequestConsent() {
    const agreed = await requestPrivacyConsent('生成血压数据分享链接');
    if (agreed) {
      await this.onPrivacyAgreed();
    }
  },

  async onPrivacyAgreed() {
    this.setData({ privacyConsented: true });
    if (!wx.getStorageSync('token')) {
      await ensureLogin();
    }
    await this.syncProfile();
  },

  async ensureConsent(reason: string): Promise<boolean> {
    if (!hasPrivacyConsent()) {
      const agreed = await requestPrivacyConsent(reason);
      if (!agreed) return false;
      this.setData({ privacyConsented: true });
    }
    if (!wx.getStorageSync('token')) {
      await ensureLogin();
    }
    return true;
  },

  async syncProfile() {
    let profile: ProfileItem | null = getActiveProfile();
    if (wx.getStorageSync('token')) {
      try {
        const synced = await fetchAndSyncProfiles();
        if (synced.activeProfile) {
          profile = synced.activeProfile;
        }
      } catch {
        // Fallback to cached profile
      }
    }
    this.setData({
      activeProfileId: profile?.id || getActiveProfileId(),
      activeProfileName: profile?.display_name || '本人',
    });
  },

  onSwitchProfileTap() {
    const { ownProfiles, caredProfiles } = getCachedProfilesBundle();
    const allProfiles = [...ownProfiles, ...caredProfiles];
    if (allProfiles.length === 0) {
      wx.navigateTo({ url: '/pages/family/index' });
      return;
    }
    const visibleProfiles = allProfiles.slice(0, 5);
    const activeId = this.data.activeProfileId;
    const itemList = visibleProfiles.map((p) => `${p.id === activeId ? '✓ ' : ''}${p.display_name}`);
    itemList.push('管理家庭成员与亲情守护...');

    wx.showActionSheet({
      itemList,
      success: (res) => {
        if (res.tapIndex === visibleProfiles.length) {
          wx.navigateTo({ url: '/pages/family/index' });
          return;
        }
        const chosen = visibleProfiles[res.tapIndex];
        if (!chosen) return;
        setActiveProfile(chosen);
        this.setData({
          activeProfileId: chosen.id,
          activeProfileName: chosen.display_name,
          shareLink: '',
          httpLink: '',
          generatedRemark: '',
        });
      },
    });
  },

  onRangeChange(e: WechatMiniprogram.RadioGroupChange) {
    this.setData({
      timeRange: e.detail.value,
    });
  },

  onFutureDataChange(e: WechatMiniprogram.SwitchChange) {
    this.setData({
      shareFutureData: e.detail.value,
    });
  },

  onRemarkInput(e: WechatMiniprogram.Input) {
    this.setData({
      remark: e.detail.value,
    });
  },

  async generateLink() {
    if (!(await this.ensureConsent('生成血压数据分享链接'))) return;
    this.setData({ isLoading: true });
    const profileId = this.data.activeProfileId || getActiveProfileId();
    const remark = this.data.remark.trim();

    try {
      const payload: Record<string, any> = {
        timeRange: this.data.timeRange,
        shareFutureData: this.data.shareFutureData,
        remark,
      };
      if (profileId > 0) {
        payload.profileId = profileId;
      }

      const res = await request<{
        token: string;
        remark?: string;
        share_future_data?: boolean;
      }>({
        url: API_ENDPOINTS.SHARE_GENERATE_TOKEN,
        method: 'POST',
        data: payload,
      });

      const httpLink = `${API_BASE_ORIGIN}/share/html/${res.token}`;

      this.setData({
        shareLink: res.token,
        httpLink,
        generatedRemark: res.remark !== undefined ? res.remark : remark,
        generatedShareFuture:
          res.share_future_data !== undefined
            ? Boolean(res.share_future_data)
            : this.data.shareFutureData,
      });

      wx.showToast({
        title: '链接生成成功',
        icon: 'success',
      });
    } catch (err) {
      console.error(err);
      wx.showToast({
        title: '生成失败',
        icon: 'none',
      });
    } finally {
      this.setData({ isLoading: false });
    }
  },

  async copyLink() {
    if (!(await this.ensureConsent('复制分享链接'))) return;
    if (!this.data.httpLink) return;
    wx.setClipboardData({
      data: this.data.httpLink,
      success: () => {
        wx.showToast({
          title: '链接已复制，发给家人即可导入',
          icon: 'none',
        });
      },
    });
  },

  goToManageLinks() {
    wx.navigateTo({ url: '/pages/share-manage/index' });
  },

  onShareAppMessage() {
    const token = this.data.shareLink;
    const name = this.data.activeProfileName || '本人';
    if (!token) {
      return {
        title: '安压宝 - 血压健康管理',
        path: '/pages/share/share',
      };
    }

    return {
      title: `「${name}」的血压与用药健康报告`,
      path: `/pages/viewer/viewer?token=${token}`,
      imageUrl: '/assets/share-cover.png',
    };
  },
});
