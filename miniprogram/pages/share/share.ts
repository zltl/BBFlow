import { API_ENDPOINTS } from '../../config';
import { hasPrivacyConsent, requestPrivacyConsent } from '../../utils/privacy';
import { ensureLogin, request } from '../../utils/request';
import {
  fetchAndSyncProfiles,
  getActiveProfile,
  getCachedProfilesBundle,
  getProfileTargets,
  isElderMode,
  ProfileItem,
  setActiveProfile,
} from '../../utils/theme';

interface ShareTokenSummary {
  token: string;
  remark?: string;
  profile_name?: string;
  access_count: number;
  imported_count?: number;
  is_revoked: boolean;
}

Page({
  data: {
    elderMode: false,
    privacyConsented: false,
    activeProfileName: '本人',
    activeProfileRoleText: '',
    targetLabel: '<135/85 mmHg',
    ownCount: 1,
    caredCount: 0,
    isLoading: false,
    loadError: '',
    networkOffline: false,
    summary: {
      total: 0,
      active: 0,
      revoked: 0,
      access: 0,
    },
    recentLinks: [] as Array<
      ShareTokenSummary & { statusLabel: string; displayTitle: string; imported_count: number }
    >,
  },

  _activeProfile: null as ProfileItem | null,

  async onShow() {
    const consented = hasPrivacyConsent();
    this.setData({
      elderMode: isElderMode(),
      privacyConsented: consented,
    });
    if (!consented) {
      return;
    }
    await this.syncProfiles();
    this.loadSummary();
  },

  async onRequestConsent() {
    const agreed = await requestPrivacyConsent('同步家庭档案与分享报告');
    if (agreed) {
      await this.onPrivacyAgreed();
    }
  },

  async onPrivacyAgreed() {
    this.setData({ privacyConsented: true });
    if (!wx.getStorageSync('token')) {
      await ensureLogin();
    }
    await this.syncProfiles();
    this.loadSummary();
  },

  async syncProfiles() {
    let profile = getActiveProfile();
    let ownCount = 1;
    let caredCount = 0;

    if (wx.getStorageSync('token')) {
      try {
        const synced = await fetchAndSyncProfiles();
        profile = synced.activeProfile;
        ownCount = synced.ownProfiles.length || 1;
        caredCount = synced.caredProfiles.length || 0;
      } catch {
        const cached = getCachedProfilesBundle();
        ownCount = cached.ownProfiles.length || 1;
        caredCount = cached.caredProfiles.length || 0;
      }
    } else {
      const cached = getCachedProfilesBundle();
      ownCount = cached.ownProfiles.length || 1;
      caredCount = cached.caredProfiles.length || 0;
    }

    this.applyProfile(profile, ownCount, caredCount);
  },

  applyProfile(profile: ProfileItem | null, ownCount?: number, caredCount?: number) {
    this._activeProfile = profile;
    const targets = getProfileTargets(profile);
    const roleText =
      profile?.role === 'viewer'
        ? '亲情守护 · 仅查看'
        : profile?.role === 'manager'
          ? '亲情守护 · 可协助管理'
          : '本人管理';
    const nextData: Record<string, any> = {
      activeProfileName: profile?.display_name || '本人',
      activeProfileRoleText: roleText,
      targetLabel: `<${targets.sysHigh}/${targets.diaHigh} mmHg`,
    };
    if (ownCount !== undefined) nextData.ownCount = ownCount;
    if (caredCount !== undefined) nextData.caredCount = caredCount;
    this.setData(nextData);
  },

  onSwitchProfileTap() {
    const { ownProfiles, caredProfiles } = getCachedProfilesBundle();
    const allProfiles = [...ownProfiles, ...caredProfiles];
    if (allProfiles.length === 0) {
      this.goToFamily();
      return;
    }
    const visibleProfiles = allProfiles.slice(0, 5);
    const activeId = this._activeProfile?.id || 0;
    const itemList = visibleProfiles.map((p) => {
      const prefix = p.id === activeId ? '✓ ' : '';
      const suffix = p.role === 'owner' ? '' : '（守护）';
      return `${prefix}${p.display_name}${suffix}`;
    });
    itemList.push('管理家庭成员与亲情守护...');

    wx.showActionSheet({
      itemList,
      success: (res) => {
        if (res.tapIndex === visibleProfiles.length) {
          this.goToFamily();
          return;
        }
        const chosen = visibleProfiles[res.tapIndex];
        if (!chosen) return;
        setActiveProfile(chosen);
        this.applyProfile(chosen);
        wx.showToast({ title: `已切换为「${chosen.display_name}」`, icon: 'success' });
      },
    });
  },

  async loadSummary() {
    const offline = !!wx.getStorageSync('network_offline') && !wx.getStorageSync('token');
    this.setData({ isLoading: true, loadError: '', networkOffline: offline });
    if (offline) {
      this.setData({ isLoading: false, loadError: '网络不可用，请检查网络后重试' });
      return;
    }
    try {
      const res = await request<{ data: ShareTokenSummary[] }>({
        url: API_ENDPOINTS.SHARE_LIST,
        method: 'GET',
        showError: false,
      });

      const tokens = (res.data || []).map((item) => {
        const isRevoked = Boolean(item.is_revoked);
        const remark = String(item.remark || '').trim();
        const profileName = String(item.profile_name || '').trim();
        const displayTitle = remark
          ? (profileName ? `${profileName} · ${remark}` : remark)
          : `${profileName || '本人'}的分享（${item.token.slice(0, 8)}...）`;
        return {
          ...item,
          imported_count: Number(item.imported_count || 0),
          displayTitle,
          statusLabel: isRevoked ? '已取消' : '长期有效',
        };
      });

      this.setData({
        summary: {
          total: tokens.length,
          active: tokens.filter((item) => !item.is_revoked).length,
          revoked: tokens.filter((item) => item.is_revoked).length,
          access: tokens.reduce((sum, item) => sum + (item.access_count || 0), 0),
        },
        recentLinks: tokens.slice(0, 3),
        loadError: '',
      });
    } catch (error) {
      console.error('Failed to load share center summary', error);
      this.setData({ loadError: '分享概况加载失败，点此重试' });
    } finally {
      this.setData({ isLoading: false });
    }
  },

  goToFamily() {
    wx.navigateTo({ url: '/pages/family/index' });
  },

  goToShareReport() {
    wx.navigateTo({ url: '/pages/share-table/share-table' });
  },

  goToCreateLink() {
    wx.navigateTo({ url: '/pages/share-link/share-link' });
  },

  goToImportShare() {
    wx.navigateTo({ url: '/pages/family/index?action=import' });
  },

  goToManageLinks() {
    wx.navigateTo({ url: '/pages/share-manage/index' });
  },

  goToExportCenter() {
    wx.navigateTo({ url: '/pages/export-center/index' });
  },
});
