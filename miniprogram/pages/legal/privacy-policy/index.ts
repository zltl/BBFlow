import { openUserAgreement } from '../../../utils/privacy';
import { isElderMode } from '../../../utils/theme';

const CONTACT_EMAIL = 'i@quant67.com';

Page({
  data: {
    elderMode: false,
    version: '2026-11-23',
    updatedDate: '2026年11月23日',
    contactEmail: CONTACT_EMAIL,
  },

  onShow() {
    this.setData({ elderMode: isElderMode() });
  },

  goToUserAgreement() {
    openUserAgreement();
  },

  goToExportCenter() {
    wx.navigateTo({ url: '/pages/export-center/index' });
  },

  copyEmail() {
    wx.setClipboardData({
      data: CONTACT_EMAIL,
      success: () => {
        wx.showToast({ title: '邮箱已复制', icon: 'success' });
      },
    });
  },
});
