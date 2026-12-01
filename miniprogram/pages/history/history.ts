import { API_ENDPOINTS } from '../../config';
import {
  BPTargets,
  evaluateBP,
  formatDateKey,
  formatDateTime,
  formatTimeHM,
  getTimePeriodLabel,
  mergeRecordsBySession,
  parseSafeDate,
  parseTags,
} from '../../utils/bp';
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

interface RawRecord {
  id: number;
  systolic: number;
  diastolic: number;
  heart_rate?: number | null;
  measured_at: string;
  tags?: any;
  note?: string;
}

Page({
  data: {
    elderMode: false,
    privacyConsented: false,
    activeProfileName: '本人',
    activeProfileRoleText: '',
    targetLabel: '<135/85 mmHg',
    isReadOnlyProfile: false,
    records: [] as any[],
    filterDate: '',
    isLoading: false,
    hasMore: false,
    autoAverage: true,
    loadError: '',
  },

  _activeProfile: null as ProfileItem | null,
  _targets: { sysHigh: 135, diaHigh: 85, sysLow: 90, diaLow: 60 } as BPTargets,
  _rawRecords: [] as RawRecord[],
  _allRecords: [] as any[],
  _pageSize: 20,
  _currentPage: 1,

  async onShow() {
    const consented = hasPrivacyConsent();
    const storageValue = wx.getStorageSync('autoAverage');
    const autoAverage = storageValue === '' ? true : Boolean(storageValue);
    this.setData({
      elderMode: isElderMode(),
      privacyConsented: consented,
      autoAverage,
    });
    if (!consented) {
      return;
    }
    await this.syncProfile();
    this.loadRecords();
  },

  async onRequestConsent() {
    const agreed = await requestPrivacyConsent('查看与管理历史血压记录');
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
    this.loadRecords();
  },

  async onPullDownRefresh() {
    if (!hasPrivacyConsent()) {
      wx.stopPullDownRefresh();
      return;
    }
    await this.syncProfile();
    await this.loadRecords();
    wx.stopPullDownRefresh();
  },

  onReachBottom() {
    if (this.data.hasMore && !this.data.isLoading) {
      this.loadMoreRecords();
    }
  },

  async syncProfile() {
    let profile = getActiveProfile();
    if (wx.getStorageSync('token')) {
      try {
        const synced = await fetchAndSyncProfiles();
        if (synced.activeProfile) {
          profile = synced.activeProfile;
        }
      } catch {
        // Use cached profile on failure
      }
    }
    this.applyProfile(profile);
  },

  applyProfile(profile: ProfileItem | null) {
    this._activeProfile = profile;
    const targets = getProfileTargets(profile);
    this._targets = targets;
    const isReadOnly = profile?.role === 'viewer';
    const roleText =
      profile?.role === 'viewer'
        ? '亲情守护 · 仅查看'
        : profile?.role === 'manager'
          ? '亲情守护 · 可协助管理'
          : '';
    this.setData({
      activeProfileName: profile?.display_name || '本人',
      activeProfileRoleText: roleText,
      targetLabel: `<${targets.sysHigh}/${targets.diaHigh} mmHg`,
      isReadOnlyProfile: isReadOnly,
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
    const activeId = this._activeProfile?.id || 0;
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
        this.applyProfile(chosen);
        this.loadRecords();
      },
    });
  },

  toggleAutoAverage() {
    const newValue = !this.data.autoAverage;
    this.setData({ autoAverage: newValue });
    wx.setStorageSync('autoAverage', newValue);
    this.rebuildList();
  },

  async loadRecords() {
    if (!wx.getStorageSync('token')) {
      this._rawRecords = [];
      this.setData({ loadError: '请先登录后再查看历史记录', records: [], hasMore: false });
      return;
    }

    const profileId = this._activeProfile?.id || 0;
    const query = profileId > 0 ? `?profile_id=${profileId}&limit=300` : '?limit=300';

    this.setData({ isLoading: true, loadError: '' });
    try {
      const res = await request<{ data: RawRecord[] }>({
        url: `${API_ENDPOINTS.RECORDS}${query}`,
        method: 'GET',
        showError: false,
      });
      this._rawRecords = Array.isArray(res?.data) ? res.data : [];
      this.rebuildList();
    } catch (err) {
      console.error('Failed to load records from server', err);
      this.setData({ loadError: '历史记录加载失败，点此重试' });
    } finally {
      this.setData({ isLoading: false });
    }
  },

  rebuildList() {
    const mergedDesc = mergeRecordsBySession(this._rawRecords, this.data.autoAverage, 15, true);
    let list = mergedDesc.map((item) => {
      const dateObj = parseSafeDate(item.measured_at);
      const dateKey = formatDateKey(dateObj);
      const dateLabel = `${dateObj.getMonth() + 1}月${dateObj.getDate()}日`;
      const timeStr = formatTimeHM(dateObj);
      const periodLabel = getTimePeriodLabel(dateObj.getHours());
      const level = evaluateBP(item.systolic, item.diastolic, this._targets);
      const tags = parseTags(item.tags);
      const hrValid =
        item.heart_rate !== null &&
        item.heart_rate !== undefined &&
        Number(item.heart_rate) > 0
          ? Number(item.heart_rate)
          : null;

      return {
        ...item,
        measuredAt: formatDateTime(dateObj),
        dateKey,
        dateLabel,
        timeStr,
        periodLabel,
        tags,
        heartRateText: hrValid !== null ? String(hrValid) : '--',
        hypertensionLevel: level,
      };
    });

    if (this.data.filterDate) {
      list = list.filter((r) => r.dateKey.startsWith(this.data.filterDate));
    }

    this._allRecords = list;
    this._currentPage = 1;
    this.renderPage(1);
  },

  loadMoreRecords() {
    this._currentPage++;
    this.renderPage(this._currentPage);
  },

  renderPage(page: number) {
    const endIndex = page * this._pageSize;
    const currentSlice = this._allRecords.slice(0, endIndex);
    const groupedRecords = this.groupRecordsByDate(currentSlice);

    this.setData({
      records: groupedRecords,
      hasMore: endIndex < this._allRecords.length,
    });
  },

  groupRecordsByDate(records: any[]) {
    const groups: Record<string, any[]> = {};
    records.forEach((record) => {
      const key = record.dateKey;
      if (!groups[key]) {
        groups[key] = [];
      }
      groups[key].push(record);
    });
    return Object.keys(groups)
      .sort((a, b) => b.localeCompare(a))
      .map((key) => ({
        dateKey: key,
        dateLabel: groups[key]?.[0]?.dateLabel || key,
        records: groups[key],
      }));
  },

  onDateFilterChange(e: WechatMiniprogram.PickerChange) {
    this.setData({ filterDate: String(e.detail.value || '') }, () => this.rebuildList());
  },

  clearDateFilter() {
    if (!this.data.filterDate) return;
    this.setData({ filterDate: '' }, () => this.rebuildList());
  },

  goToRecord() {
    wx.switchTab({ url: '/pages/record/record' });
  },

  showDetail(e: WechatMiniprogram.TouchEvent) {
    const item = e.currentTarget.dataset.item;
    if (!item) return;

    const tagsLabel = Array.isArray(item.tags) && item.tags.length > 0 ? item.tags.join('、') : '无';
    const mergedLabel = item._mergedCount > 1 ? `\n同次合并：${item._mergedCount} 次均值` : '';
    const content = `时间：${item.measuredAt}\n高压：${item.systolic} mmHg\n低压：${item.diastolic} mmHg\n心率：${item.heartRateText}\n评估：${item.hypertensionLevel?.text || ''}${mergedLabel}\n标签：${tagsLabel}\n备注：${item.note || '无'}`;

    if (this.data.isReadOnlyProfile) {
      wx.showModal({
        title: '记录详情',
        content,
        showCancel: false,
      });
      return;
    }

    wx.showActionSheet({
      itemList: ['查看详情', '编辑记录', '删除记录'],
      success: (res) => {
        if (res.tapIndex === 0) {
          wx.showModal({
            title: '记录详情',
            content,
            showCancel: false,
          });
        } else if (res.tapIndex === 1) {
          wx.setStorageSync('pending_edit_record_id', item.id);
          wx.switchTab({ url: '/pages/record/record' });
        } else if (res.tapIndex === 2) {
          this.deleteRecord(item.id);
        }
      },
    });
  },

  async deleteRecord(id: number) {
    if (!id) return;
    const confirm = await new Promise<boolean>((resolve) => {
      wx.showModal({
        title: '删除记录',
        content: '确认删除这条血压记录吗？',
        confirmColor: '#cf1322',
        success: (res) => resolve(!!res.confirm),
      });
    });
    if (!confirm) return;
    try {
      await request({
        url: `${API_ENDPOINTS.RECORDS}/${id}`,
        method: 'DELETE',
      });
      wx.showToast({ title: '已删除', icon: 'success' });
      this.loadRecords();
    } catch (error) {
      console.error('Failed to delete record', error);
    }
  },
});
