import { API_ENDPOINTS } from '../../config';
import { downloadFile } from '../../utils/download';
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
    activeProfileId: 0,
    activeProfileName: '本人',
    exportingJson: false,
    exportingCsv: false,
    deletingAccount: false,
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
    const agreed = await requestPrivacyConsent('导出数据备份与管理账号');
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
        });
      },
    });
  },

  buildProfileQuery(): string {
    const profileId = this.data.activeProfileId || getActiveProfileId();
    return profileId > 0 ? `?profile_id=${profileId}` : '';
  },

  async exportJson() {
    if (!(await this.ensureConsent('导出 JSON 健康数据备份'))) return;
    this.setData({ exportingJson: true });
    try {
      const filePath = await downloadFile({
        url: `${API_ENDPOINTS.EXPORT_JSON}${this.buildProfileQuery()}`,
        showLoadingTitle: '导出 JSON 中...',
      });
      this.handleFile(filePath, `${this.data.activeProfileName || '血压'}数据备份.json`);
    } catch (error) {
      console.error('Failed to export json', error);
    } finally {
      this.setData({ exportingJson: false });
    }
  },

  async exportCsv() {
    if (!(await this.ensureConsent('导出 CSV 血压记录表格'))) return;
    this.setData({ exportingCsv: true });
    try {
      const filePath = await downloadFile({
        url: `${API_ENDPOINTS.EXPORT_CSV}${this.buildProfileQuery()}`,
        showLoadingTitle: '导出 CSV 中...',
        openDocument: true,
      });
      this.handleFile(filePath, `${this.data.activeProfileName || '血压'}记录表.csv`);
    } catch (error) {
      console.error('Failed to export csv', error);
    } finally {
      this.setData({ exportingCsv: false });
    }
  },

  handleFile(filePath: string, fileName: string) {
    const canShare = wx.canIUse('shareFileMessage');
    if (canShare) {
      wx.shareFileMessage({
        filePath,
        fileName,
        success: () => wx.showToast({ title: '文件已就绪', icon: 'success' }),
        fail: () => this.saveFile(filePath),
      });
      return;
    }
    this.saveFile(filePath);
  },

  saveFile(filePath: string) {
    wx.saveFile({
      tempFilePath: filePath,
      success: () => wx.showToast({ title: '文件已保存', icon: 'success' }),
      fail: () => wx.showToast({ title: '文件已下载，可继续转发', icon: 'none' }),
    });
  },

  async deleteAccount() {
    if (!(await this.ensureConsent('验证身份并删除账号数据'))) return;
    wx.showModal({
      title: '删除账号',
      content: '删除后将清空血压记录、家庭档案、分享链接、用药数据和工单记录，此操作不可恢复。',
      confirmText: '继续删除',
      confirmColor: '#cf1322',
      success: (firstConfirm) => {
        if (!firstConfirm.confirm) return;
        wx.showModal({
          title: '请再次确认',
          content: '确定永久删除当前账号和全部数据吗？',
          confirmText: '确认删除',
          confirmColor: '#cf1322',
          success: async (secondConfirm) => {
            if (!secondConfirm.confirm) return;
            this.setData({ deletingAccount: true });
            try {
              const res = await request<{ message: string }>({
                url: API_ENDPOINTS.DELETE_ACCOUNT,
                method: 'DELETE',
              });
              wx.clearStorageSync();
              wx.showModal({
                title: '已删除',
                content: res.message || '账号已删除',
                showCancel: false,
                success: () => wx.reLaunch({ url: '/pages/record/record' }),
              });
            } catch (error) {
              console.error('Failed to delete account', error);
            } finally {
              this.setData({ deletingAccount: false });
            }
          },
        });
      },
    });
  },
});
