import { API_ENDPOINTS, DEFAULT_LIMITS } from '../../config';
import {
  hasPrivacyConsent,
  openPrivacyPolicy,
  openUserAgreement,
  openWeChatPrivacyContract,
  requestPrivacyConsent,
  revokePrivacyConsent,
} from '../../utils/privacy';
import { ensureLogin, request } from '../../utils/request';
import {
  applyServerUIMode,
  getActiveProfile,
  isElderMode,
  setElderMode,
} from '../../utils/theme';

interface AdminAnalytics {
  total_users: number;
  total_records: number;
  total_ocr: number;
  recent_signups: number;
  active_users: number;
}

interface AdminUserResult {
  openid: string;
  nickname?: string | null;
  is_admin: boolean;
  created_at: string;
}

Page({
  data: {
    elderMode: false,
    privacyConsented: false,
    activeProfileName: '本人',

    openid: '',
    isAdmin: false,
    dataQuota: DEFAULT_LIMITS.DATA_ENTRIES,
    ocrQuota: DEFAULT_LIMITS.OCR_TIMES,
    dataUsed: 0,
    ocrUsed: 0,
    subscribeQuota: 0,

    // Feedback
    types: ['功能需求', '用户反馈'],
    selectedType: 0,
    selectedTypeDisplay: '功能需求',
    content: '',
    contact: '',
    feedbackAgreed: false,

    // Admin
    adminAnalytics: null as AdminAnalytics | null,
    adminSearchQuery: '',
    adminSearchResults: [] as AdminUserResult[],
  },

  onShow() {
    const consented = hasPrivacyConsent();
    const openid = consented ? (wx.getStorageSync('openid') || '') : '';
    const active = getActiveProfile();
    this.setData({
      privacyConsented: consented,
      openid,
      elderMode: isElderMode(),
      activeProfileName: active?.display_name || '本人',
      ...(consented
        ? {}
        : {
            isAdmin: false,
            adminAnalytics: null,
            adminSearchResults: [],
          }),
    });
    if (consented) {
      this.loadUserInfo();
    }
  },

  onElderModeChange(e: WechatMiniprogram.SwitchChange) {
    const enabled = !!e.detail.value;
    setElderMode(enabled);
    this.setData({ elderMode: enabled });
    wx.showToast({
      title: enabled ? '已开启长辈大字模式' : '已切换为标准模式',
      icon: 'none',
    });
  },

  async loadUserInfo() {
    if (!hasPrivacyConsent()) return;
    try {
      if (!wx.getStorageSync('token')) {
        await ensureLogin();
      }
      const res: any = await request({
        url: API_ENDPOINTS.USER_INFO,
        method: 'GET',
        showError: false,
      });
      if (res?.ui_mode) {
        const effectiveElder = applyServerUIMode(res.ui_mode);
        if (effectiveElder !== this.data.elderMode) {
          this.setData({ elderMode: effectiveElder });
        }
      }
      this.setData({
        openid: res?.openid || wx.getStorageSync('openid') || this.data.openid,
        isAdmin: !!res?.is_admin,
        dataQuota: res?.data_quota || DEFAULT_LIMITS.DATA_ENTRIES,
        ocrQuota: res?.ocr_quota || DEFAULT_LIMITS.OCR_TIMES,
        dataUsed: res?.data_used || 0,
        ocrUsed: res?.ocr_used || 0,
        subscribeQuota: Number(res?.subscribe_quota || 0),
      });
      if (res?.is_admin) {
        this.loadAdminAnalytics();
      }
    } catch (err) {
      console.error('Failed to load user info:', err);
    }
  },

  copyOpenid() {
    if (!this.data.privacyConsented) {
      this.onRequestConsent();
      return;
    }
    if (this.data.openid) {
      wx.setClipboardData({
        data: this.data.openid,
        success: () => wx.showToast({ title: '已复制', icon: 'success' }),
      });
    }
  },

  openUserAgreement() {
    openUserAgreement();
  },

  openPrivacyPolicy() {
    openPrivacyPolicy();
  },

  openWxPrivacyContract() {
    openWeChatPrivacyContract();
  },

  async onRequestConsent() {
    const agreed = await requestPrivacyConsent('同步账号、使用设备标识及健康管理服务');
    if (agreed) {
      await this.onPrivacyAgreed();
    }
  },

  async onPrivacyAgreed() {
    this.setData({ privacyConsented: true });
    await ensureLogin();
    this.setData({
      openid: wx.getStorageSync('openid') || '',
    });
    this.loadUserInfo();
  },

  onRevokeConsent() {
    wx.showModal({
      title: '撤回隐私授权',
      content: '撤回后将立即停止收集个人信息并清除本地登录态与缓存，恢复为仅浏览模式（云端已存数据不会自动删除，如需彻底删除可前往「数据导出与备份」注销账号）。确认撤回吗？',
      confirmText: '确认撤回',
      confirmColor: '#cf1322',
      success: (res) => {
        if (!res.confirm) return;
        revokePrivacyConsent();
        this.setData({
          privacyConsented: false,
          feedbackAgreed: false,
          openid: '',
          isAdmin: false,
          dataUsed: 0,
          ocrUsed: 0,
          subscribeQuota: 0,
          adminAnalytics: null,
          adminSearchResults: [],
        });
        wx.showToast({ title: '已撤回隐私授权', icon: 'none' });
      },
    });
  },

  toggleFeedbackAgreed() {
    this.setData({ feedbackAgreed: !this.data.feedbackAgreed });
  },

  onShareAppMessage() {
    return {
      title: '安压宝 - 免费公益家庭血压与用药管理工具',
      path: '/pages/record/record',
    };
  },

  goToFamily() {
    wx.navigateTo({ url: '/pages/family/index' });
  },

  goToMedications() {
    wx.navigateTo({ url: '/pages/medications/index' });
  },

  goToShareManage() {
    wx.navigateTo({ url: '/pages/share-manage/index' });
  },

  goToExportCenter() {
    wx.navigateTo({ url: '/pages/export-center/index' });
  },

  goToGuide() {
    wx.navigateTo({ url: '/pages/guide/guide' });
  },

  goToTickets() {
    wx.navigateTo({ url: '/pages/tickets/index' });
  },

  // Feedback
  onTypeChange(e: WechatMiniprogram.PickerChange) {
    const i = Number(e.detail.value || 0);
    this.setData({
      selectedType: i,
      selectedTypeDisplay: this.data.types[i] || '功能需求',
    });
  },

  onContentInput(e: WechatMiniprogram.Input) {
    this.setData({ content: e.detail.value });
  },

  onContactInput(e: WechatMiniprogram.Input) {
    this.setData({ contact: e.detail.value });
  },

  async onSubmitFeedback() {
    if (!this.data.content.trim()) {
      wx.showToast({ title: '请填写内容', icon: 'none' });
      return;
    }
    if (!this.data.feedbackAgreed) {
      wx.showModal({
        title: '请先同意协议',
        content: '提交建议与反馈（含选填联系方式）前，请先阅读并勾选同意《用户服务协议》和《隐私政策》。',
        showCancel: false,
        confirmText: '我知道了',
      });
      return;
    }
    if (!hasPrivacyConsent()) {
      const ok = await requestPrivacyConsent('提交建议与反馈');
      if (!ok) return;
      this.setData({ privacyConsented: true });
    }
    if (!wx.getStorageSync('token')) {
      const token = await ensureLogin();
      if (!token) {
        wx.showToast({ title: '登录不可用，请检查网络后重试', icon: 'none' });
        return;
      }
      this.setData({ openid: wx.getStorageSync('openid') || '' });
    }

    const payload = {
      type: this.data.selectedType === 0 ? 'feature' : 'feedback',
      content: this.data.content.trim(),
      contact: this.data.contact.trim(),
    };
    try {
      const res: any = await request({
        url: API_ENDPOINTS.FEEDBACK,
        method: 'POST',
        data: payload,
      });
      wx.showToast({ title: res?.message || '提交成功', icon: 'success' });
      this.setData({ content: '', contact: '', feedbackAgreed: false });
    } catch (err: any) {
      wx.showToast({ title: err?.data?.error || err?.message || '提交失败', icon: 'none' });
    }
  },

  // Admin
  async loadAdminAnalytics() {
    try {
      const res: any = await request({
        url: API_ENDPOINTS.ADMIN_ANALYTICS,
        method: 'GET',
        showError: false,
      });
      this.setData({ adminAnalytics: res });
    } catch (err) {
      console.error('Failed to load admin analytics:', err);
    }
  },

  onAdminSearchInput(e: WechatMiniprogram.Input) {
    this.setData({ adminSearchQuery: e.detail.value });
  },

  async onSearchUsers() {
    const keyword = this.data.adminSearchQuery.trim();
    if (!keyword) {
      wx.showToast({ title: '请输入 openid 或昵称', icon: 'none' });
      return;
    }
    try {
      const res: any = await request({
        url: `${API_ENDPOINTS.ADMIN_USER_SEARCH}?q=${encodeURIComponent(keyword)}`,
        method: 'GET',
        showError: false,
      });
      this.setData({ adminSearchResults: res?.data || [] });
    } catch (err) {
      console.error('Failed to search users:', err);
    }
  },
});
