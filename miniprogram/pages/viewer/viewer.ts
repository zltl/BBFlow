import { API_ENDPOINTS } from '../../config';
import {
  averageHeartRate,
  BPTargets,
  evaluateBP,
  formatDateTime,
  getTimePeriodLabel,
  parseSafeDate,
  parseTags,
} from '../../utils/bp';
import { hasPrivacyConsent, requestPrivacyConsent } from '../../utils/privacy';
import { ensureLogin, request } from '../../utils/request';
import { fetchAndSyncProfiles, isElderMode } from '../../utils/theme';

interface ViewerRecord {
  systolic: number;
  diastolic: number;
  heart_rate?: number | null;
  measured_at: string;
  measured_at_text?: string;
  period_label?: string;
  tags?: any;
  note?: string;
  arm?: string;
  displayTime: string;
  periodLabel: string;
  parsedTags: string[];
  heartRateText: string;
  armLabel: string;
  sysTone: string;
  diaTone: string;
  levelText: string;
  levelColor: string;
  levelBg: string;
}

interface ViewerMedication {
  name: string;
  brand_name?: string;
  dosage?: string;
  frequency?: string;
  schedule_times?: string[];
  taken_count?: number;
  expected_count?: number;
  adherence_rate?: number;
  displayName: string;
  scheduleText: string;
  adherenceText: string;
}

interface ViewerSummary {
  count: number;
  avgBpText: string;
  targetRateText: string;
  morningText: string;
  eveningText: string;
  avgHrText: string;
  abnormalCount: number;
  hypotensionCount: number;
}

Page({
  data: {
    elderMode: false,
    isLoading: true,
    isLoadingMore: false,
    error: '',
    displayName: '用户',
    avatarUrl: '/assets/default-avatar.png',
    targetLabel: '<135/85 mmHg',
    validityText: '',
    canImport: false,
    isImporting: false,
    importedSuccess: false,
    hasMore: false,
    summary: null as ViewerSummary | null,
    medications: [] as ViewerMedication[],
    records: [] as ViewerRecord[],
  },

  _token: '',
  _page: 1,
  _targets: { sysHigh: 135, diaHigh: 85, sysLow: 90, diaLow: 60 } as BPTargets,

  onLoad(options: Record<string, string | undefined>) {
    this.setData({ elderMode: isElderMode() });
    const token = String(options?.token || '').trim();
    if (token) {
      this._token = token;
      this.loadSharedData(token, 1, false);
    } else {
      this.setData({ isLoading: false, error: '无效的分享链接' });
    }
  },

  onShow() {
    this.setData({ elderMode: isElderMode() });
  },

  formatRecord(item: any, targets: BPTargets): ViewerRecord {
    const d = parseSafeDate(item.measured_at);
    const displayTime = item.measured_at_text || formatDateTime(d);
    const periodLabel = item.period_label || getTimePeriodLabel(d.getHours());
    const parsedTags = parseTags(item.tags);
    const evalInfo = evaluateBP(Number(item.systolic), Number(item.diastolic), targets);
    const hrNum =
      item.heart_rate !== null && item.heart_rate !== undefined && Number(item.heart_rate) > 0
        ? Number(item.heart_rate)
        : null;
    const armLabel = item.arm === 'left' ? '左臂' : item.arm === 'right' ? '右臂' : '';

    const sysTone =
      item.systolic < targets.sysLow
        ? 'hypo'
        : item.systolic >= targets.sysHigh
          ? 'high'
          : '';
    const diaTone =
      item.diastolic < targets.diaLow
        ? 'hypo'
        : item.diastolic >= targets.diaHigh
          ? 'high'
          : '';

    return {
      ...item,
      displayTime,
      periodLabel,
      parsedTags,
      heartRateText: hrNum !== null ? String(hrNum) : '--',
      armLabel,
      sysTone,
      diaTone,
      levelText: evalInfo.text,
      levelColor: evalInfo.color,
      levelBg: evalInfo.bgColor,
    };
  },

  buildSummary(rawSummary: any, records: any[], targets: BPTargets): ViewerSummary {
    if (rawSummary && typeof rawSummary === 'object' && Number(rawSummary.count) >= 0) {
      const count = Number(rawSummary.count || 0);
      const avgSys = Number(rawSummary.avg_sys || 0);
      const avgDia = Number(rawSummary.avg_dia || 0);
      const targetRate =
        rawSummary.target_rate !== undefined
          ? Number(rawSummary.target_rate)
          : Number(rawSummary.normal_rate || 0);
      const morningCount = Number(rawSummary.morning_count || 0);
      const eveningCount = Number(rawSummary.evening_count || 0);
      const hasHr = Boolean(rawSummary.has_hr) && Number(rawSummary.avg_hr || 0) > 0;

      return {
        count,
        avgBpText: count > 0 && avgSys > 0 ? `${avgSys}/${avgDia}` : '--/--',
        targetRateText: count > 0 ? `${Math.round(targetRate)}%` : '--',
        morningText:
          morningCount > 0
            ? `${rawSummary.morning_avg_sys}/${rawSummary.morning_avg_dia}`
            : '--',
        eveningText:
          eveningCount > 0
            ? `${rawSummary.evening_avg_sys}/${rawSummary.evening_avg_dia}`
            : '--',
        avgHrText: hasHr ? `${rawSummary.avg_hr}` : '--',
        abnormalCount: Number(rawSummary.abnormal_count || 0),
        hypotensionCount: Number(rawSummary.hypotension_count || 0),
      };
    }

    // Fallback computation from records
    const count = records.length;
    if (count === 0) {
      return {
        count: 0,
        avgBpText: '--/--',
        targetRateText: '--',
        morningText: '--',
        eveningText: '--',
        avgHrText: '--',
        abnormalCount: 0,
        hypotensionCount: 0,
      };
    }
    const avgSys = Math.round(records.reduce((s, r) => s + Number(r.systolic || 0), 0) / count);
    const avgDia = Math.round(records.reduce((s, r) => s + Number(r.diastolic || 0), 0) / count);
    const avgHR = averageHeartRate(records);
    let inTarget = 0;
    let abnormal = 0;
    let hypo = 0;
    records.forEach((r) => {
      const isHypo = r.systolic < targets.sysLow || r.diastolic < targets.diaLow;
      const isHigh = r.systolic >= targets.sysHigh || r.diastolic >= targets.diaHigh;
      if (isHypo) hypo++;
      if (isHigh) abnormal++;
      if (!isHypo && !isHigh) inTarget++;
    });

    return {
      count,
      avgBpText: `${avgSys}/${avgDia}`,
      targetRateText: `${Math.round((inTarget / count) * 100)}%`,
      morningText: '--',
      eveningText: '--',
      avgHrText: avgHR !== null ? String(avgHR) : '--',
      abnormalCount: abnormal,
      hypotensionCount: hypo,
    };
  },

  async loadSharedData(token: string, page: number, append: boolean) {
    if (append) {
      this.setData({ isLoadingMore: true });
    } else {
      this.setData({ isLoading: true, error: '' });
    }

    try {
      const res = await request<any>({
        url: `/share/view/${token}?page=${page}&pageSize=50`,
        method: 'GET',
        skipAuth: true,
        showError: false,
      });

      const profile = res?.profile || null;
      const owner = res?.owner || {};
      const meta = res?.meta || {};

      const targets: BPTargets = {
        sysHigh: profile?.target_sys_high > 0 ? profile.target_sys_high : 135,
        diaHigh: profile?.target_dia_high > 0 ? profile.target_dia_high : 85,
        sysLow: profile?.target_sys_low > 0 ? profile.target_sys_low : 90,
        diaLow: profile?.target_dia_low > 0 ? profile.target_dia_low : 60,
      };
      this._targets = targets;

      const rawRecords = Array.isArray(res?.records) ? res.records : [];
      const formatted = rawRecords.map((item: any) => this.formatRecord(item, targets));
      const mergedRecords = append ? [...this.data.records, ...formatted] : formatted;

      const rawName = String(profile?.display_name || '').trim();
      const ownerNick = String(owner?.nickname || '').trim();
      const displayName =
        rawName && rawName !== '本人' ? rawName : ownerNick || rawName || '用户';

      const shareFutureData = Boolean(meta?.shareFutureData);
      const validityText = shareFutureData
        ? '长期有效 · 实时同步新数据'
        : '长期有效 · 当前数据快照';

      const medications: ViewerMedication[] = (
        Array.isArray(res?.medications) ? res.medications : []
      ).map((m: any) => ({
        ...m,
        displayName: m.brand_name ? `${m.name}（${m.brand_name}）` : String(m.name || ''),
        scheduleText:
          Array.isArray(m.schedule_times) && m.schedule_times.length > 0
            ? m.schedule_times.join('、')
            : '',
        adherenceText:
          m.adherence_rate !== undefined && m.adherence_rate !== null
            ? `${Math.round(Number(m.adherence_rate))}%`
            : '--',
      }));

      this._page = page;
      const updates: Record<string, any> = {
        records: mergedRecords,
        hasMore: Boolean(meta?.hasMore),
        isLoading: false,
        isLoadingMore: false,
      };

      if (!append) {
        updates.displayName = displayName;
        updates.avatarUrl = owner?.avatar_url || '/assets/default-avatar.png';
        updates.targetLabel = `<${targets.sysHigh}/${targets.diaHigh} mmHg`;
        updates.validityText = validityText;
        updates.canImport = shareFutureData;
        updates.summary = this.buildSummary(res?.summary, rawRecords, targets);
        updates.medications = medications;
      }

      this.setData(updates);
    } catch (err: any) {
      console.error('Failed to load shared data', err);
      let msg = '加载失败，请稍后重试';
      if (err?.statusCode === 404) msg = '链接无效或已失效';
      if (err?.statusCode === 410) msg = '分享链接已被取消';

      if (append) {
        wx.showToast({ title: msg, icon: 'none' });
        this.setData({ isLoadingMore: false });
      } else {
        this.setData({
          isLoading: false,
          error: msg,
        });
      }
    }
  },

  loadMore() {
    if (!this.data.hasMore || this.data.isLoadingMore || !this._token) return;
    this.loadSharedData(this._token, this._page + 1, true);
  },

  async importToFamily() {
    if (!this._token || this.data.isImporting || this.data.importedSuccess) return;
    if (!hasPrivacyConsent()) {
      const agreed = await requestPrivacyConsent('导入家人数据到您的家庭档案');
      if (!agreed) return;
    }
    const defaultContent =
      this.data.displayName && this.data.displayName !== '用户' && this.data.displayName !== '本人'
        ? this.data.displayName
        : '';

    wx.showModal({
      title: '导入到我的家人档案',
      content: defaultContent,
      editable: true,
      placeholderText: '给家人写个备注（选填，如：爸爸、妈妈）',
      confirmText: '确认导入',
      success: async (res) => {
        if (!res.confirm) return;
        const remark = String(res.content || '').trim();
        this.setData({ isImporting: true });
        try {
          if (!wx.getStorageSync('token')) {
            const loginToken = await ensureLogin();
            if (!loginToken) {
              wx.showToast({ title: '请先登录后再导入', icon: 'none' });
              return;
            }
          }

          await request({
            url: API_ENDPOINTS.SHARE_IMPORT,
            method: 'POST',
            data: { token: this._token, remark },
          });

          fetchAndSyncProfiles().catch(() => {});
          this.setData({ importedSuccess: true });

          wx.showModal({
            title: '导入成功',
            content: '已加入「我守护的家人」，之后打开小程序即可实时查看对方的最新血压与用药。',
            confirmText: '立即查看',
            cancelText: '留在本页',
            success: (mRes) => {
              if (mRes.confirm) {
                wx.navigateTo({ url: '/pages/family/index' });
              }
            },
          });
        } catch (err) {
          console.error('Failed to import shared profile from viewer', err);
        } finally {
          this.setData({ isImporting: false });
        }
      },
    });
  },

  onGoHome() {
    wx.reLaunch({ url: '/pages/record/record' });
  },
});
