import { API_ENDPOINTS } from '../../config';
import {
  hasPrivacyConsent,
  openPrivacyPolicy,
  openUserAgreement,
  requestPrivacyConsent,
} from '../../utils/privacy';
import { ensureLogin, request } from '../../utils/request';
import { isElderMode } from '../../utils/theme';

interface TicketItem {
  id: number;
  subject: string;
  status: string;
  priority: string;
  created_at: string;
  updated_at: string;
  statusLabel?: string;
  updatedAtText?: string;
}

Page({
  data: {
    elderMode: false,
    privacyConsented: false,
    ticketAgreed: false,
    isLoading: false,
    subject: '',
    content: '',
    tickets: [] as TicketItem[],
  },

  onShow() {
    const consented = hasPrivacyConsent();
    this.setData({
      elderMode: isElderMode(),
      privacyConsented: consented,
    });
    if (consented) {
      this.loadTickets();
    }
  },

  openUserAgreement() {
    openUserAgreement();
  },

  openPrivacyPolicy() {
    openPrivacyPolicy();
  },

  toggleTicketAgreed() {
    this.setData({ ticketAgreed: !this.data.ticketAgreed });
  },

  async onRequestConsent() {
    const agreed = await requestPrivacyConsent('提交与查看帮助工单');
    if (agreed) {
      await this.onPrivacyAgreed();
    }
  },

  async onPrivacyAgreed() {
    this.setData({ privacyConsented: true });
    if (!wx.getStorageSync('token')) {
      await ensureLogin();
    }
    this.loadTickets();
  },

  async loadTickets() {
    if (!hasPrivacyConsent()) return;
    this.setData({ isLoading: true });
    try {
      if (!wx.getStorageSync('token')) {
        await ensureLogin();
      }
      const res = await request<{ data: TicketItem[] }>({
        url: API_ENDPOINTS.TICKETS,
        method: 'GET',
        showError: false,
      });

      this.setData({
        tickets: (res.data || []).map((item) => ({
          ...item,
          statusLabel: item.status === 'closed' ? '已关闭' : '处理中',
          updatedAtText: this.formatTime(item.updated_at),
        })),
      });
    } catch (error) {
      console.error('Failed to load tickets', error);
    } finally {
      this.setData({ isLoading: false });
    }
  },

  onSubjectInput(e: WechatMiniprogram.Input) {
    this.setData({ subject: e.detail.value });
  },

  onContentInput(e: WechatMiniprogram.Input) {
    this.setData({ content: e.detail.value });
  },

  async createTicket() {
    const subject = this.data.subject.trim();
    const content = this.data.content.trim();
    if (!subject || !content) {
      wx.showToast({ title: '请填写主题和问题描述', icon: 'none' });
      return;
    }
    if (!this.data.ticketAgreed) {
      wx.showModal({
        title: '请先同意协议',
        content: '提交工单前，请先阅读并勾选同意《用户服务协议》和《隐私政策》。',
        showCancel: false,
        confirmText: '我知道了',
      });
      return;
    }
    if (!hasPrivacyConsent()) {
      const agreed = await requestPrivacyConsent('提交帮助工单');
      if (!agreed) return;
      this.setData({ privacyConsented: true });
    }
    if (!wx.getStorageSync('token')) {
      const token = await ensureLogin();
      if (!token) {
        wx.showToast({ title: '登录不可用，请检查网络后重试', icon: 'none' });
        return;
      }
    }

    try {
      await request({
        url: API_ENDPOINTS.TICKETS,
        method: 'POST',
        data: { subject, content },
      });
      wx.showToast({ title: '工单已提交', icon: 'success' });
      this.setData({ subject: '', content: '', ticketAgreed: false });
      this.loadTickets();
    } catch (error) {
      console.error('Failed to create ticket', error);
    }
  },

  openTicket(e: WechatMiniprogram.TouchEvent) {
    const item = e.currentTarget.dataset.item as TicketItem;
    if (!item) return;
    wx.navigateTo({
      url: `/pages/tickets/detail?id=${item.id}&subject=${encodeURIComponent(item.subject)}&status=${item.status}`,
    });
  },

  formatTime(value: string) {
    return new Date(value).toLocaleString();
  },
});
