import { API_BASE_ORIGIN, API_ENDPOINTS } from '../../config';
import { formatDateTime, parseSafeDate } from '../../utils/bp';
import { hasPrivacyConsent, requestPrivacyConsent } from '../../utils/privacy';
import { ensureLogin, request } from '../../utils/request';
import {
  getActiveProfile,
  getActiveProfileId,
  isElderMode,
} from '../../utils/theme';

interface ShareTokenItem {
  token: string;
  profile_id?: number | null;
  profile_name?: string;
  remark?: string;
  time_range: string;
  share_future_data: boolean;
  never_expires?: boolean;
  expires_at?: string | null;
  created_at: string;
  is_revoked: boolean;
  access_count: number;
  last_accessed_at?: string | null;
  imported_count?: number;
  statusLabel?: string;
  statusTone?: 'active' | 'muted';
  validityText?: string;
  createdAtText?: string;
  lastAccessedText?: string;
}

Page({
  data: {
    elderMode: false,
    privacyConsented: false,
    activeProfileName: '本人',
    activeProfileId: 0,
    filterByProfile: true,
    isLoading: false,
    tokens: [] as ShareTokenItem[],
    activeCount: 0,
    revokedCount: 0,
    totalAccessCount: 0,
  },

  onShow() {
    const consented = hasPrivacyConsent();
    const active = getActiveProfile();
    this.setData({
      elderMode: isElderMode(),
      privacyConsented: consented,
      activeProfileId: active?.id || getActiveProfileId(),
      activeProfileName: active?.display_name || '本人',
    });
    if (consented) {
      this.loadTokens();
    }
  },

  async onRequestConsent() {
    const agreed = await requestPrivacyConsent('查看与管理分享链接');
    if (agreed) {
      await this.onPrivacyAgreed();
    }
  },

  async onPrivacyAgreed() {
    this.setData({ privacyConsented: true });
    if (!wx.getStorageSync('token')) {
      await ensureLogin();
    }
    this.loadTokens();
  },

  toggleScope() {
    this.setData(
      { filterByProfile: !this.data.filterByProfile },
      () => this.loadTokens()
    );
  },

  async loadTokens() {
    this.setData({ isLoading: true });
    const profileId = this.data.filterByProfile ? this.data.activeProfileId : 0;
    const query = profileId > 0 ? `?profile_id=${profileId}` : '';

    try {
      const res = await request<{ data: ShareTokenItem[] }>({
        url: `${API_ENDPOINTS.SHARE_LIST}${query}`,
        method: 'GET',
        showError: false,
      });

      const tokens = (res.data || []).map((item) => {
        const isRevoked = Boolean(item.is_revoked);
        return {
          ...item,
          remark: String(item.remark || '').trim(),
          imported_count: Number(item.imported_count || 0),
          statusLabel: isRevoked ? '已取消' : '生效中',
          statusTone: (isRevoked ? 'muted' : 'active') as ShareTokenItem['statusTone'],
          validityText: isRevoked ? '已取消' : '长期有效',
          createdAtText: this.formatTime(item.created_at),
          lastAccessedText: this.formatTime(item.last_accessed_at),
        };
      });

      this.setData({
        tokens,
        activeCount: tokens.filter((item) => item.statusTone === 'active').length,
        revokedCount: tokens.filter((item) => item.is_revoked).length,
        totalAccessCount: tokens.reduce((sum, item) => sum + (item.access_count || 0), 0),
      });
    } catch (error) {
      console.error('Failed to load share tokens', error);
    } finally {
      this.setData({ isLoading: false });
    }
  },

  copyLink(e: WechatMiniprogram.TouchEvent) {
    const token = e.currentTarget.dataset.token;
    if (!token) return;

    wx.setClipboardData({
      data: `${API_BASE_ORIGIN}/share/html/${token}`,
      success: () => wx.showToast({ title: '链接已复制', icon: 'success' }),
    });
  },

  editRemark(e: WechatMiniprogram.TouchEvent) {
    const token = String(e.currentTarget.dataset.token || '').trim();
    const currentRemark = String(e.currentTarget.dataset.remark || '');
    if (!token) return;

    wx.showModal({
      title: '修改分享备注',
      content: currentRemark,
      editable: true,
      placeholderText: '如：给女儿看（留空则清除备注）',
      confirmText: '保存',
      success: async (res) => {
        if (!res.confirm) return;
        const nextRemark = String(res.content || '').trim();
        try {
          await request({
            url: `${API_ENDPOINTS.SHARE_REMARK_PREFIX}/${token}`,
            method: 'PUT',
            data: { remark: nextRemark },
          });
          wx.showToast({ title: '备注已更新', icon: 'success' });
          this.loadTokens();
        } catch (error) {
          console.error('Failed to update share remark', error);
        }
      },
    });
  },

  revokeToken(e: WechatMiniprogram.TouchEvent) {
    const token = e.currentTarget.dataset.token;
    if (!token) return;

    wx.showModal({
      title: '取消分享链接',
      content: '取消后，通过该链接打开的网页和已导入的家人将立即停止查看您的数据，确认继续吗？',
      confirmColor: '#cf1322',
      confirmText: '确认取消',
      success: async (res) => {
        if (!res.confirm) return;

        try {
          await request({
            url: `${API_ENDPOINTS.SHARE_REVOKE_PREFIX}/${token}`,
            method: 'POST',
          });
          wx.showToast({ title: '已取消分享', icon: 'success' });
          this.loadTokens();
        } catch (error) {
          console.error('Failed to revoke token', error);
        }
      },
    });
  },

  goCreateLink() {
    wx.navigateTo({ url: '/pages/share-link/share-link' });
  },

  formatTime(value?: string | null) {
    if (!value) return '暂无';
    return formatDateTime(parseSafeDate(value));
  },
});
