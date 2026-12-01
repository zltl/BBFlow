import { API_ENDPOINTS } from '../../config';
import {
  averageHeartRate,
  BPLevelInfo,
  BPTargets,
  evaluateBP,
  formatDateKey,
  formatDateTime,
  formatMonthDay,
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

interface RawBPRecord {
  id: number;
  systolic: number;
  diastolic: number;
  heart_rate?: number | null;
  measured_at: string;
  tags?: any;
  note?: string;
  arm?: string;
  posture?: string;
  profile_id?: number;
}

interface ChartPointMeta {
  x: number;
  y: number;
  key: string;
  record: RawBPRecord & { _mergedCount?: number };
}

interface PinnedPointData {
  visible: boolean;
  key: string;
  dateTime: string;
  period: string;
  systolic: number;
  diastolic: number;
  heartRateText: string;
  pulsePressure: number;
  levelText: string;
  levelColor: string;
  levelBg: string;
  mergedCount: number;
  isDefaultLatest: boolean;
}

function classifyInsightTone(item: any): string {
  const type = String(item?.type || '').toLowerCase();
  const level = String(item?.level || '').toLowerCase();
  const title = String(item?.title || '');
  if (type === 'hypotension' || level === 'hypotension' || title.includes('低血压') || title.includes('偏低')) {
    return 'hypotension';
  }
  if (level === 'critical') return 'critical';
  if (level === 'warning') return 'warning';
  if (level === 'good' || level === 'positive' || type === 'positive') return 'positive';
  return 'info';
}

Page({
  data: {
    elderMode: false,
    privacyConsented: false,
    activeProfile: null as ProfileItem | null,
    activeProfileName: '本人',
    activeProfileRoleText: '',
    isReadOnlyProfile: false,
    targetLabel: '<135/85 mmHg',
    targets: { sysHigh: 135, diaHigh: 85, sysLow: 90, diaLow: 60 } as BPTargets,

    // Charts
    canvasWidth: 320,
    scrollLeft: 0,
    canvasWidthHR: 320,
    scrollLeftHR: 0,
    autoAverage: true,
    chartEmpty: true,
    hrChartEmpty: true,
    pinnedPoint: {
      visible: false,
      key: '',
      dateTime: '',
      period: '',
      systolic: 0,
      diastolic: 0,
      heartRateText: '--',
      pulsePressure: 0,
      levelText: '',
      levelColor: '#389e0d',
      levelBg: '#f6ffed',
      mergedCount: 1,
      isDefaultLatest: true,
    } as PinnedPointData,

    // Insights
    insightsLoading: false,
    insightsError: '',
    insightsDays: 30,
    insights: [] as Array<{ title: string; message: string; level: string; tone: string }>,
    insightSummary: {
      recordCount: 0,
      targetRateText: '--',
      avgBpText: '--/--',
      morningBpText: '晨 --',
      eveningBpText: '晚 --',
      hrPpText: '--',
      avgHeartRateText: '--',
      avgPulsePressureText: '--',
    },

    // History section
    historyRecords: [] as any[],
    filterDate: '',
    isLoadingRecords: false,
    hasMoreHistory: false,
    viewMode: 'list' as 'list' | 'table',
    totalRecordCount: 0,
    tableData: [] as any[],
    recordsError: '',
  },

  // Internal state
  _rawRecords: [] as RawBPRecord[],
  _chartAllRecords: [] as Array<RawBPRecord & { _mergedCount?: number }>,
  _displayedChartRecords: [] as Array<RawBPRecord & { _mergedCount?: number }>,
  _chartPoints: [] as ChartPointMeta[],
  _selectedPointKey: '' as string,
  _renderedCount: 0,
  _isLoadingMoreChart: false,
  CHART_PAGE_SIZE: 30,

  _historyAllRecords: [] as any[],
  _historyPageSize: 20,
  _historyCurrentPage: 1,

  _scrollSource: null as 'BP' | 'HR' | null,
  _scrollTimeout: null as number | null,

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

    await this.syncActiveProfile();
    this.loadInsights();
    this.loadRecordsOnce();
  },

  async onRequestConsent() {
    const agreed = await requestPrivacyConsent('查看血压趋势与健康洞察');
    if (agreed) {
      await this.onPrivacyAgreed();
    }
  },

  async onPrivacyAgreed() {
    this.setData({ privacyConsented: true });
    if (!wx.getStorageSync('token')) {
      await ensureLogin();
    }
    await this.syncActiveProfile();
    this.loadInsights();
    this.loadRecordsOnce();
  },

  async syncActiveProfile() {
    let profile = getActiveProfile();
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
    this.applyProfileState(profile);
  },

  applyProfileState(profile: ProfileItem | null) {
    const targets = getProfileTargets(profile);
    const name = profile?.display_name || '本人';
    const isReadOnly = profile?.role === 'viewer';
    const roleText =
      profile?.role === 'viewer'
        ? '亲情守护 · 仅查看'
        : profile?.role === 'manager'
          ? '亲情守护 · 可协助管理'
          : '';
    this.setData({
      activeProfile: profile,
      activeProfileName: name,
      activeProfileRoleText: roleText,
      isReadOnlyProfile: isReadOnly,
      targets,
      targetLabel: `<${targets.sysHigh}/${targets.diaHigh} mmHg`,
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
    const activeId = this.data.activeProfile?.id || 0;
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
          wx.navigateTo({ url: '/pages/family/index' });
          return;
        }
        const chosen = visibleProfiles[res.tapIndex];
        if (!chosen) return;
        setActiveProfile(chosen);
        this.applyProfileState(chosen);
        this._selectedPointKey = '';
        this.loadInsights();
        this.loadRecordsOnce();
      },
    });
  },

  goToFamily() {
    wx.navigateTo({ url: '/pages/family/index' });
  },

  goToMedications() {
    wx.navigateTo({ url: '/pages/medications/index' });
  },

  goToFullHistory() {
    wx.navigateTo({ url: '/pages/history/history' });
  },

  goToRecord() {
    wx.switchTab({ url: '/pages/record/record' });
  },

  toggleAutoAverage() {
    const newValue = !this.data.autoAverage;
    this.setData({ autoAverage: newValue });
    wx.setStorageSync('autoAverage', newValue);
    this._selectedPointKey = '';
    this.rebuildViewsFromRawRecords();
  },

  // ========== Unified Single Fetch for Chart + History ==========

  async loadRecordsOnce() {
    if (!hasPrivacyConsent()) return;
    if (!wx.getStorageSync('token')) {
      this._rawRecords = [];
      this.setData({
        recordsError: '请先登录后再查看记录',
        historyRecords: [],
        tableData: [],
        chartEmpty: true,
        hrChartEmpty: true,
        'pinnedPoint.visible': false,
      });
      return;
    }

    const profileId = this.data.activeProfile?.id || 0;
    const query = profileId > 0 ? `?profile_id=${profileId}&limit=300` : '?limit=300';

    this.setData({ isLoadingRecords: true, recordsError: '' });
    try {
      const res = await request<{ data: RawBPRecord[] }>({
        url: `${API_ENDPOINTS.RECORDS}${query}`,
        method: 'GET',
        showError: false,
      });
      this._rawRecords = Array.isArray(res?.data) ? res.data : [];
      this.rebuildViewsFromRawRecords();
    } catch (err) {
      console.error('Failed to load trend records', err);
      this.setData({ recordsError: '记录加载失败，点此重试' });
    } finally {
      this.setData({ isLoadingRecords: false });
    }
  },

  rebuildViewsFromRawRecords() {
    const raw = this._rawRecords;
    const autoAverage = this.data.autoAverage;
    const targets = this.data.targets;

    // 1. Chart dataset (ascending, deterministic 15-min merge)
    const chartRecords = mergeRecordsBySession(raw, autoAverage, 15, false);
    this._chartAllRecords = chartRecords;

    if (chartRecords.length === 0) {
      this._displayedChartRecords = [];
      this._chartPoints = [];
      this.setData({
        chartEmpty: true,
        hrChartEmpty: true,
        'pinnedPoint.visible': false,
      });
    } else {
      this._renderedCount = Math.min(this.CHART_PAGE_SIZE, chartRecords.length);
      const displayRecords = chartRecords.slice(-this._renderedCount);
      this._displayedChartRecords = displayRecords;

      const latest = displayRecords[displayRecords.length - 1];
      const latestKey = `${latest.id}_${latest.measured_at}`;
      if (!this._selectedPointKey || !displayRecords.some((r) => `${r.id}_${r.measured_at}` === this._selectedPointKey)) {
        this._selectedPointKey = latestKey;
      }
      const selectedRecord =
        displayRecords.find((r) => `${r.id}_${r.measured_at}` === this._selectedPointKey) || latest;

      const width = this.calculateWidth(displayRecords);
      const hasHR = displayRecords.some((r) => r.heart_rate !== null && r.heart_rate !== undefined && Number(r.heart_rate) > 0);

      this.setData(
        {
          chartEmpty: false,
          hrChartEmpty: !hasHR,
          canvasWidth: width,
          canvasWidthHR: width,
          scrollLeft: width,
          scrollLeftHR: width,
          pinnedPoint: this.buildPinnedPoint(selectedRecord, selectedRecord === latest),
        },
        () => {
          this.drawChart(displayRecords);
          if (hasHR) {
            this.drawHeartRateChart(displayRecords);
          }
        }
      );
    }

    // 2. History dataset (same 15-min merge, descending, then optional month filter)
    const mergedDesc = mergeRecordsBySession(raw, autoAverage, 15, true);
    let processed = mergedDesc.map((item) => {
      const dateObj = parseSafeDate(item.measured_at);
      const dateKey = formatDateKey(dateObj);
      const month = dateObj.getMonth() + 1;
      const day = dateObj.getDate();
      const timeStr = formatTimeHM(dateObj);
      const periodLabel = getTimePeriodLabel(dateObj.getHours());
      const level: BPLevelInfo = evaluateBP(item.systolic, item.diastolic, targets);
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
        dateLabel: `${month}月${day}日`,
        timeStr,
        periodLabel,
        tags,
        heartRateText: hrValid !== null ? String(hrValid) : '--',
        hypertensionLevel: level,
      };
    });

    if (this.data.filterDate) {
      processed = processed.filter((r) => r.dateKey.startsWith(this.data.filterDate));
    }

    this._historyAllRecords = processed;
    this._historyCurrentPage = 1;
    this.renderHistoryPage(1);

    if (this.data.viewMode === 'table') {
      const tableData = this.processTableData();
      this.setData({
        totalRecordCount: processed.length,
        tableData,
      });
    }
  },

  buildPinnedPoint(
    r: RawBPRecord & { _mergedCount?: number },
    isDefaultLatest: boolean
  ): PinnedPointData {
    const d = parseSafeDate(r.measured_at);
    const evalInfo = evaluateBP(r.systolic, r.diastolic, this.data.targets);
    const hrVal =
      r.heart_rate !== null && r.heart_rate !== undefined && Number(r.heart_rate) > 0
        ? String(r.heart_rate)
        : '--';
    return {
      visible: true,
      key: `${r.id}_${r.measured_at}`,
      dateTime: `${formatMonthDay(d)} ${formatTimeHM(d)}`,
      period: getTimePeriodLabel(d.getHours()),
      systolic: r.systolic,
      diastolic: r.diastolic,
      heartRateText: hrVal,
      pulsePressure: evalInfo.pulsePressure,
      levelText: evalInfo.text,
      levelColor: evalInfo.color,
      levelBg: evalInfo.bgColor,
      mergedCount: r._mergedCount || 1,
      isDefaultLatest,
    };
  },

  // ========== Insights ==========

  async loadInsights() {
    if (!hasPrivacyConsent() || !wx.getStorageSync('token')) return;
    const profileId = this.data.activeProfile?.id || 0;
    const profileQuery = profileId > 0 ? `&profile_id=${profileId}` : '';

    this.setData({ insightsLoading: true, insightsError: '' });
    try {
      const res = await request<any>({
        url: `${API_ENDPOINTS.INSIGHTS}?days=${this.data.insightsDays}${profileQuery}`,
        method: 'GET',
        showError: false,
      });

      const count = Number(res?.record_count || 0);
      const avgSys = Math.round(Number(res?.avg_systolic || 0));
      const avgDia = Math.round(Number(res?.avg_diastolic || 0));
      const avgHR = Math.round(Number(res?.avg_heart_rate || 0));
      const avgPP =
        res?.avg_pulse_pressure !== undefined && res?.avg_pulse_pressure !== null
          ? Math.round(Number(res.avg_pulse_pressure))
          : avgSys > 0 && avgDia > 0
            ? avgSys - avgDia
            : 0;

      const morningSys = Math.round(Number(res?.morning_avg_sys || 0));
      const morningDia = Math.round(Number(res?.morning_avg_dia || 0));
      const eveningSys = Math.round(Number(res?.evening_avg_sys || 0));
      const eveningDia = Math.round(Number(res?.evening_avg_dia || 0));

      const targetRateVal =
        res?.target_rate !== undefined && res?.target_rate !== null
          ? Math.round(Number(res.target_rate))
          : null;

      const morningBpText =
        morningSys > 0
          ? morningDia > 0
            ? `晨 ${morningSys}/${morningDia}`
            : `晨 ${morningSys}/--`
          : '晨 --';
      const eveningBpText =
        eveningSys > 0
          ? eveningDia > 0
            ? `晚 ${eveningSys}/${eveningDia}`
            : `晚 ${eveningSys}/--`
          : '晚 --';

      const avgHeartRateText = avgHR > 0 ? `${avgHR}` : '--';
      const avgPulsePressureText = count > 0 && avgPP > 0 ? `${avgPP}` : '--';

      this.setData({
        insights: (Array.isArray(res?.insights) ? res.insights : []).map((item: any) => ({
          title: String(item.title || ''),
          message: String(item.message || ''),
          level: String(item.level || 'info'),
          tone: classifyInsightTone(item),
        })),
        insightSummary: {
          recordCount: count,
          targetRateText: count > 0 && targetRateVal !== null ? `${targetRateVal}%` : '--',
          avgBpText: count > 0 && avgSys > 0 ? `${avgSys}/${avgDia}` : '--/--',
          morningBpText,
          eveningBpText,
          hrPpText: `${avgHeartRateText} / ${avgPulsePressureText}`,
          avgHeartRateText,
          avgPulsePressureText,
        },
        insightsError: '',
      });
    } catch (error) {
      console.error('Failed to load insights', error);
      this.setData({ insightsError: '健康洞察加载失败' });
    } finally {
      this.setData({ insightsLoading: false });
    }
  },

  onInsightsRangeChange(e: WechatMiniprogram.TouchEvent) {
    const days = Number(e.currentTarget.dataset.days);
    if (!days || days === this.data.insightsDays) return;
    this.setData({ insightsDays: days }, () => this.loadInsights());
  },

  // ========== Charts ==========

  calculateWidth(records: RawBPRecord[]): number {
    const days = Array.from(new Set(records.map((r) => formatDateKey(r.measured_at))));
    const pixelsPerDay = 180;
    return Math.max(320, days.length * pixelsPerDay + 80);
  },

  onScrollToLeft() {
    if (this._isLoadingMoreChart || this._renderedCount >= this._chartAllRecords.length) return;

    this._isLoadingMoreChart = true;
    const oldWidth = this.data.canvasWidth;

    this._renderedCount = Math.min(this._renderedCount + this.CHART_PAGE_SIZE, this._chartAllRecords.length);
    const displayRecords = this._chartAllRecords.slice(-this._renderedCount);
    this._displayedChartRecords = displayRecords;

    const newWidth = this.calculateWidth(displayRecords);
    const scrollDiff = newWidth - oldWidth;
    const hasHR = displayRecords.some((r) => r.heart_rate !== null && r.heart_rate !== undefined && Number(r.heart_rate) > 0);

    this.setData(
      {
        canvasWidth: newWidth,
        canvasWidthHR: newWidth,
        scrollLeft: this.data.scrollLeft + scrollDiff,
        scrollLeftHR: this.data.scrollLeftHR + scrollDiff,
        hrChartEmpty: !hasHR,
      },
      () => {
        this.drawChart(displayRecords);
        if (hasHR) {
          this.drawHeartRateChart(displayRecords);
        }
        setTimeout(() => {
          this._isLoadingMoreChart = false;
        }, 400);
      }
    );
  },

  drawSmoothLine(ctx: any, points: { x: number; y: number }[], tension: number = 0.5) {
    if (points.length < 2) return;
    ctx.moveTo(points[0].x, points[0].y);
    if (points.length === 2) {
      ctx.lineTo(points[1].x, points[1].y);
      return;
    }
    for (let i = 0; i < points.length - 1; i++) {
      const p0 = points[i === 0 ? i : i - 1];
      const p1 = points[i];
      const p2 = points[i + 1];
      const p3 = points[i + 2 < points.length ? i + 2 : i + 1];

      const cp1x = p1.x + ((p2.x - p0.x) / 6) * tension;
      const cp1y = p1.y + ((p2.y - p0.y) / 6) * tension;
      const cp2x = p2.x - ((p3.x - p1.x) / 6) * tension;
      const cp2y = p2.y - ((p3.y - p1.y) / 6) * tension;

      ctx.bezierCurveTo(cp1x, cp1y, cp2x, cp2y, p2.x, p2.y);
    }
  },

  handleBPScroll(e: WechatMiniprogram.ScrollViewScroll) {
    if (this._scrollSource === 'HR') return;
    this._scrollSource = 'BP';
    this.setData({ scrollLeftHR: e.detail.scrollLeft });
    this._resetScrollSource();
  },

  handleHRScroll(e: WechatMiniprogram.ScrollViewScroll) {
    if (this._scrollSource === 'BP') return;
    this._scrollSource = 'HR';
    this.setData({ scrollLeft: e.detail.scrollLeft });
    this._resetScrollSource();
  },

  _resetScrollSource() {
    if (this._scrollTimeout) clearTimeout(this._scrollTimeout);
    this._scrollTimeout = setTimeout(() => {
      this._scrollSource = null;
    }, 100) as unknown as number;
  },

  onChartTap(e: any) {
    const clientX =
      typeof e?.detail?.x === 'number'
        ? e.detail.x
        : typeof e?.touches?.[0]?.clientX === 'number'
          ? e.touches[0].clientX
          : null;
    if (clientX === null) return;
    this.selectNearestChartPointByClientX(clientX);
  },

  onChartLongPress(e: any) {
    const touch = e?.touches?.[0];
    const clientX =
      typeof touch?.clientX === 'number'
        ? touch.clientX
        : typeof e?.detail?.x === 'number'
          ? e.detail.x
          : null;
    if (clientX !== null) {
      this.selectNearestChartPointByClientX(clientX);
      return;
    }
    if (typeof touch?.x === 'number') {
      this.selectNearestChartPointByCanvasX(touch.x);
    }
  },

  selectNearestChartPointByClientX(clientX: number) {
    if (!this._chartPoints.length) return;
    wx.createSelectorQuery()
      .select('#trendChart')
      .boundingClientRect((rect) => {
        if (!rect) return;
        const canvasX = clientX - rect.left;
        this.selectNearestChartPointByCanvasX(canvasX);
      })
      .exec();
  },

  selectNearestChartPointByCanvasX(canvasX: number) {
    if (!this._chartPoints.length) return;
    let minDist = Infinity;
    let nearest: ChartPointMeta | null = null;
    for (const pt of this._chartPoints) {
      const dist = Math.abs(pt.x - canvasX);
      if (dist < minDist) {
        minDist = dist;
        nearest = pt;
      }
    }
    if (!nearest || minDist > 60) return;

    this._selectedPointKey = nearest.key;
    this.setData({
      pinnedPoint: this.buildPinnedPoint(nearest.record, false),
    });
    this.drawChart(this._displayedChartRecords);
  },

  drawChart(records: Array<RawBPRecord & { _mergedCount?: number }>) {
    if (!records || records.length === 0) return;
    const sysInfo = wx.getSystemInfoSync();
    const targets = this.data.targets;

    const days = Array.from(new Set(records.map((r) => formatDateKey(r.measured_at)))).sort();
    const pixelsPerDay = 180;
    const calculatedWidth = Math.max(320, days.length * pixelsPerDay + 80);

    const query = wx.createSelectorQuery();
    query.select('#trendChart').fields({ node: true, size: true });
    query.select('#yAxisBP').fields({ node: true, size: true });

    query.exec((res) => {
      if (!res[0] || !res[1] || !res[0].node || !res[1].node) return;

      const canvas = res[0].node;
      const ctx = canvas.getContext('2d');
      const yAxisCanvas = res[1].node;
      const yCtx = yAxisCanvas.getContext('2d');

      const dpr = sysInfo.pixelRatio;
      const width = calculatedWidth;
      const height = res[0].height;
      const yAxisWidth = res[1].width;

      canvas.width = width * dpr;
      canvas.height = height * dpr;
      ctx.scale(dpr, dpr);

      yAxisCanvas.width = yAxisWidth * dpr;
      yAxisCanvas.height = height * dpr;
      yCtx.scale(dpr, dpr);

      const paddingLeft = yAxisWidth + 12;
      const paddingRight = 24;
      const paddingTop = 28;
      const paddingBottom = 42;
      const graphHeight = height - paddingTop - paddingBottom;

      ctx.clearRect(0, 0, width, height);
      yCtx.clearRect(0, 0, yAxisWidth, height);

      ctx.fillStyle = '#ffffff';
      ctx.fillRect(0, 0, width, height);
      yCtx.fillStyle = 'rgba(255, 255, 255, 0.92)';
      yCtx.fillRect(0, 0, yAxisWidth, height);

      const allValues = records.flatMap((r) => [r.systolic, r.diastolic]);
      let minVal = Math.floor(Math.min(...allValues, targets.diaLow) / 20) * 20 - 20;
      let maxVal = Math.ceil(Math.max(...allValues, targets.sysHigh) / 20) * 20 + 20;
      if (minVal > 40) minVal = 40;
      if (minVal < 20) minVal = 20;
      if (maxVal < 180) maxVal = 180;

      const stepSize = 20;
      const range = maxVal - minVal;
      const ySteps = Math.round(range / stepSize);

      const getY = (val: number) =>
        paddingTop + graphHeight - ((val - minVal) / range) * graphHeight;

      const getX = (dateStrRaw: string) => {
        const d = parseSafeDate(dateStrRaw);
        const dayKey = formatDateKey(d);
        const dayIndex = days.indexOf(dayKey);
        if (dayIndex === -1) return paddingLeft;
        const dayStartX = paddingLeft + dayIndex * pixelsPerDay;
        const msInDay =
          (d.getHours() * 3600 + d.getMinutes() * 60 + d.getSeconds()) * 1000 +
          d.getMilliseconds();
        return dayStartX + (msInDay / (24 * 3600 * 1000)) * pixelsPerDay;
      };

      this._chartPoints = records.map((r) => ({
        x: getX(r.measured_at),
        y: getY(r.systolic),
        key: `${r.id}_${r.measured_at}`,
        record: r,
      }));

      // Personalized background zones
      const bands = [
        { min: 0, max: targets.sysLow, color: 'rgba(114, 46, 209, 0.06)' },
        { min: targets.sysLow, max: targets.sysHigh, color: 'rgba(82, 196, 26, 0.08)' },
        { min: targets.sysHigh, max: 160, color: 'rgba(250, 173, 20, 0.09)' },
        { min: 160, max: 300, color: 'rgba(255, 77, 79, 0.09)' },
      ];
      bands.forEach((band) => {
        if (band.max > minVal && band.min < maxVal) {
          const yTop = getY(Math.min(band.max, maxVal));
          const yBottom = getY(Math.max(band.min, minVal));
          ctx.fillStyle = band.color;
          ctx.fillRect(paddingLeft, yTop, width - paddingLeft - paddingRight, yBottom - yTop);
        }
      });

      // Horizontal grid lines & Y labels
      ctx.strokeStyle = 'rgba(36, 41, 46, 0.1)';
      ctx.lineWidth = 1;
      ctx.setLineDash([4, 4]);
      for (let i = 0; i <= ySteps; i++) {
        const y = paddingTop + (i / ySteps) * graphHeight;
        ctx.beginPath();
        ctx.moveTo(paddingLeft, y);
        ctx.lineTo(width - paddingRight, y);
        ctx.stroke();

        const val = maxVal - i * stepSize;
        yCtx.fillStyle = '#64748b';
        yCtx.font = this.data.elderMode ? '12px sans-serif' : '11px sans-serif';
        yCtx.textAlign = 'right';
        yCtx.textBaseline = 'middle';
        yCtx.fillText(Math.round(val).toString(), yAxisWidth - 5, y);
      }
      ctx.setLineDash([]);

      // Dashed personal target reference lines
      const drawTargetRefLine = (val: number, color: string, label: string) => {
        if (val <= minVal || val >= maxVal) return;
        const y = getY(val);
        ctx.save();
        ctx.beginPath();
        ctx.setLineDash([6, 4]);
        ctx.strokeStyle = color;
        ctx.lineWidth = 1.4;
        ctx.moveTo(paddingLeft, y);
        ctx.lineTo(width - paddingRight, y);
        ctx.stroke();
        ctx.setLineDash([]);
        ctx.fillStyle = color;
        ctx.font = 'bold 10px sans-serif';
        ctx.textAlign = 'right';
        ctx.textBaseline = 'bottom';
        ctx.fillText(label, width - paddingRight - 4, y - 3);
        ctx.restore();
      };
      drawTargetRefLine(targets.sysHigh, '#fa541c', `目标高压 ${targets.sysHigh}`);
      drawTargetRefLine(targets.diaHigh, '#1677ff', `目标低压 ${targets.diaHigh}`);

      // Day grid & date labels
      ctx.textAlign = 'center';
      days.forEach((dayStr, index) => {
        const dayStartX = paddingLeft + index * pixelsPerDay;
        const dayCenterX = dayStartX + pixelsPerDay / 2;

        ctx.beginPath();
        ctx.moveTo(dayStartX, paddingTop);
        ctx.lineTo(dayStartX, height - paddingBottom);
        ctx.strokeStyle = 'rgba(36, 41, 46, 0.16)';
        ctx.lineWidth = 1;
        ctx.stroke();

        const noonX = dayStartX + pixelsPerDay * 0.5;
        ctx.beginPath();
        ctx.setLineDash([4, 4]);
        ctx.moveTo(noonX, paddingTop);
        ctx.lineTo(noonX, height - paddingBottom);
        ctx.strokeStyle = 'rgba(36, 41, 46, 0.08)';
        ctx.stroke();
        ctx.setLineDash([]);

        const [, month, day] = dayStr.split('-');
        ctx.fillStyle = '#64748b';
        ctx.font = this.data.elderMode ? '12px sans-serif' : '11px sans-serif';
        ctx.fillText(`${parseInt(month, 10)}/${parseInt(day, 10)}`, dayCenterX, height - paddingBottom + 24);
      });

      const finalX = paddingLeft + days.length * pixelsPerDay;
      ctx.beginPath();
      ctx.moveTo(finalX, paddingTop);
      ctx.lineTo(finalX, height - paddingBottom);
      ctx.strokeStyle = 'rgba(36, 41, 46, 0.16)';
      ctx.stroke();

      // Vertical highlight guide for selected point
      const selectedPt = this._chartPoints.find((p) => p.key === this._selectedPointKey);
      if (selectedPt) {
        ctx.save();
        ctx.beginPath();
        ctx.setLineDash([3, 3]);
        ctx.strokeStyle = 'rgba(22, 119, 255, 0.55)';
        ctx.lineWidth = 1.5;
        ctx.moveTo(selectedPt.x, paddingTop);
        ctx.lineTo(selectedPt.x, height - paddingBottom);
        ctx.stroke();
        ctx.restore();
      }

      // Draw Systolic & Diastolic series
      const drawSeries = (
        dataKey: 'systolic' | 'diastolic',
        baseColor: string,
        lowLimit: number,
        highLimit: number,
        labelPos: 'top' | 'bottom'
      ) => {
        const points = records.map((r) => ({
          x: getX(r.measured_at),
          y: getY(r[dataKey]),
        }));

        ctx.beginPath();
        ctx.strokeStyle = baseColor;
        ctx.lineWidth = 2.5;
        ctx.lineJoin = 'round';
        this.drawSmoothLine(ctx, points, 0.85);
        ctx.stroke();

        records.forEach((r, idx) => {
          const x = points[idx].x;
          const y = points[idx].y;
          const val = r[dataKey];
          const isHigh = val >= highLimit;
          const isLow = val < lowLimit;
          const isSelected = `${r.id}_${r.measured_at}` === this._selectedPointKey;

          const pointColor = isLow ? '#722ed1' : isHigh ? '#cf1322' : baseColor;

          if (isSelected) {
            ctx.beginPath();
            ctx.arc(x, y, 8, 0, Math.PI * 2);
            ctx.fillStyle = 'rgba(22, 119, 255, 0.18)';
            ctx.fill();
          }

          ctx.beginPath();
          ctx.arc(x, y, isSelected ? 5.5 : 4, 0, Math.PI * 2);
          ctx.fillStyle = pointColor;
          ctx.fill();

          ctx.save();
          ctx.fillStyle = isLow ? '#722ed1' : isHigh ? '#cf1322' : '#1f2937';
          const fontSize = this.data.elderMode ? 13 : 12;
          ctx.font = isHigh || isLow || isSelected ? `bold ${fontSize}px sans-serif` : `${fontSize}px sans-serif`;
          ctx.textAlign = 'center';
          ctx.textBaseline = labelPos === 'top' ? 'bottom' : 'top';
          ctx.fillText(String(val), x, y + (labelPos === 'top' ? -9 : 9));
          ctx.restore();
        });
      };

      drawSeries('systolic', '#FF6B6B', targets.sysLow, targets.sysHigh, 'top');
      drawSeries('diastolic', '#4D96FF', targets.diaLow, targets.diaHigh, 'bottom');
    });
  },

  drawHeartRateChart(records: Array<RawBPRecord & { _mergedCount?: number }>) {
    const sysInfo = wx.getSystemInfoSync();
    const days = Array.from(new Set(records.map((r) => formatDateKey(r.measured_at)))).sort();
    const pixelsPerDay = 180;
    const calculatedWidth = Math.max(320, days.length * pixelsPerDay + 80);

    const query = wx.createSelectorQuery();
    query.select('#heartRateChart').fields({ node: true, size: true });
    query.select('#yAxisHR').fields({ node: true, size: true });

    query.exec((res) => {
      if (!res[0] || !res[1] || !res[0].node || !res[1].node) return;

      const canvas = res[0].node;
      const ctx = canvas.getContext('2d');
      const yAxisCanvas = res[1].node;
      const yCtx = yAxisCanvas.getContext('2d');

      const dpr = sysInfo.pixelRatio;
      const width = calculatedWidth;
      const height = res[0].height;
      const yAxisWidth = res[1].width;

      canvas.width = width * dpr;
      canvas.height = height * dpr;
      ctx.scale(dpr, dpr);

      yAxisCanvas.width = yAxisWidth * dpr;
      yAxisCanvas.height = height * dpr;
      yCtx.scale(dpr, dpr);

      const paddingLeft = yAxisWidth + 12;
      const paddingRight = 24;
      const paddingTop = 26;
      const paddingBottom = 40;
      const graphHeight = height - paddingTop - paddingBottom;

      ctx.clearRect(0, 0, width, height);
      yCtx.clearRect(0, 0, yAxisWidth, height);

      ctx.fillStyle = '#ffffff';
      ctx.fillRect(0, 0, width, height);
      yCtx.fillStyle = 'rgba(255, 255, 255, 0.92)';
      yCtx.fillRect(0, 0, yAxisWidth, height);

      const hrRecords = records.filter(
        (r) => r.heart_rate !== null && r.heart_rate !== undefined && Number(r.heart_rate) > 0
      );
      if (hrRecords.length === 0) return;

      const hrValues = hrRecords.map((r) => Number(r.heart_rate));
      const stepSize = 20;
      let minVal = Math.floor(Math.min(...hrValues) / stepSize) * stepSize;
      let maxVal = Math.ceil(Math.max(...hrValues) / stepSize) * stepSize;
      if (minVal > 40) minVal = 40;
      if (maxVal < 120) maxVal = 120;

      const range = maxVal - minVal;
      const ySteps = Math.round(range / stepSize);

      const getY = (val: number) =>
        paddingTop + graphHeight - ((val - minVal) / range) * graphHeight;

      const getX = (dateStrRaw: string) => {
        const d = parseSafeDate(dateStrRaw);
        const dayKey = formatDateKey(d);
        const dayIndex = days.indexOf(dayKey);
        if (dayIndex === -1) return paddingLeft;
        const dayStartX = paddingLeft + dayIndex * pixelsPerDay;
        const msInDay =
          (d.getHours() * 3600 + d.getMinutes() * 60 + d.getSeconds()) * 1000 +
          d.getMilliseconds();
        return dayStartX + (msInDay / (24 * 3600 * 1000)) * pixelsPerDay;
      };

      // Grid lines
      ctx.strokeStyle = '#E5E7EB';
      ctx.lineWidth = 1;
      ctx.setLineDash([4, 4]);
      for (let i = 0; i <= ySteps; i++) {
        const y = paddingTop + graphHeight - ((i * stepSize) / range) * graphHeight;
        ctx.beginPath();
        ctx.moveTo(paddingLeft, y);
        ctx.lineTo(width - paddingRight, y);
        ctx.stroke();

        const val = minVal + i * stepSize;
        yCtx.fillStyle = '#64748b';
        yCtx.font = this.data.elderMode ? '12px sans-serif' : '11px sans-serif';
        yCtx.textAlign = 'right';
        yCtx.textBaseline = 'middle';
        yCtx.fillText(String(val), yAxisWidth - 6, y);
      }
      ctx.setLineDash([]);

      // Day grid
      ctx.textAlign = 'center';
      days.forEach((dayStr, index) => {
        const dayStartX = paddingLeft + index * pixelsPerDay;
        const dayCenterX = dayStartX + pixelsPerDay / 2;

        ctx.beginPath();
        ctx.moveTo(dayStartX, paddingTop);
        ctx.lineTo(dayStartX, height - paddingBottom);
        ctx.strokeStyle = '#E5E7EB';
        ctx.lineWidth = 1;
        ctx.stroke();

        const [, month, day] = dayStr.split('-');
        ctx.fillStyle = '#64748b';
        ctx.font = this.data.elderMode ? '12px sans-serif' : '11px sans-serif';
        ctx.fillText(`${parseInt(month, 10)}/${parseInt(day, 10)}`, dayCenterX, height - 14);
      });

      const color = '#FAAD14';
      const hrPoints = hrRecords.map((r) => ({
        x: getX(r.measured_at),
        y: getY(Number(r.heart_rate)),
      }));

      ctx.beginPath();
      ctx.strokeStyle = color;
      ctx.lineWidth = 2.5;
      ctx.lineJoin = 'round';
      this.drawSmoothLine(ctx, hrPoints, 0.85);
      ctx.stroke();

      hrRecords.forEach((r, idx) => {
        const x = hrPoints[idx].x;
        const y = hrPoints[idx].y;
        const val = Number(r.heart_rate);
        const isAbnormal = val > 100 || val < 60;

        ctx.beginPath();
        ctx.arc(x, y, 4, 0, Math.PI * 2);
        ctx.fillStyle = isAbnormal ? '#cf1322' : color;
        ctx.fill();

        ctx.save();
        ctx.fillStyle = isAbnormal ? '#cf1322' : '#334155';
        ctx.font = isAbnormal ? 'bold 12px sans-serif' : '12px sans-serif';
        ctx.textAlign = 'center';
        ctx.textBaseline = 'bottom';
        ctx.fillText(String(val), x, y - 9);
        ctx.restore();
      });
    });
  },

  // ========== History Section Methods ==========

  onReachBottom() {
    if (this.data.viewMode === 'list' && this.data.hasMoreHistory && !this.data.isLoadingRecords) {
      this._historyCurrentPage++;
      this.renderHistoryPage(this._historyCurrentPage);
    }
  },

  renderHistoryPage(page: number) {
    const endIndex = page * this._historyPageSize;
    const slice = this._historyAllRecords.slice(0, endIndex);
    const grouped = this.groupRecordsByDate(slice);

    this.setData({
      historyRecords: grouped,
      hasMoreHistory: endIndex < this._historyAllRecords.length,
    });
  },

  groupRecordsByDate(records: any[]) {
    const groups: Record<string, any[]> = {};
    records.forEach((record) => {
      const dateKey = record.dateKey;
      if (!groups[dateKey]) {
        groups[dateKey] = [];
      }
      groups[dateKey].push(record);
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
    this.setData(
      { filterDate: String(e.detail.value || '') },
      () => this.rebuildViewsFromRawRecords()
    );
  },

  clearDateFilter() {
    if (!this.data.filterDate) return;
    this.setData({ filterDate: '' }, () => this.rebuildViewsFromRawRecords());
  },

  showDetail(e: WechatMiniprogram.TouchEvent) {
    const item = e.currentTarget.dataset.item;
    if (!item) return;

    const hrLabel = item.heartRateText || '--';
    const tagsLabel = Array.isArray(item.tags) && item.tags.length > 0 ? item.tags.join('、') : '无';
    const mergedLabel = item._mergedCount > 1 ? `\n同次合并：${item._mergedCount} 次均值` : '';
    const detailContent = `时间：${item.measuredAt}\n高压：${item.systolic} mmHg\n低压：${item.diastolic} mmHg\n心率：${hrLabel}\n评估：${item.hypertensionLevel?.text || ''}${mergedLabel}\n标签：${tagsLabel}\n备注：${item.note || '无'}`;

    if (this.data.isReadOnlyProfile) {
      wx.showModal({
        title: '记录详情',
        content: detailContent,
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
            content: detailContent,
            showCancel: false,
          });
        } else if (res.tapIndex === 1) {
          wx.setStorageSync('pending_edit_record_id', item.id);
          wx.switchTab({ url: '/pages/record/record' });
        } else if (res.tapIndex === 2) {
          this.deleteHistoryRecord(item.id);
        }
      },
    });
  },

  async deleteHistoryRecord(id: number) {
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
      this.loadRecordsOnce();
      this.loadInsights();
    } catch (error) {
      console.error('Failed to delete record', error);
    }
  },

  switchToListView() {
    this.setData({ viewMode: 'list' });
  },

  switchToTableView() {
    const tableData = this.processTableData();
    this.setData({
      viewMode: 'table',
      totalRecordCount: this._historyAllRecords.length,
      tableData,
    });
  },

  processTableData() {
    const allRecords = this._historyAllRecords;
    if (!allRecords || allRecords.length === 0) return [];

    const targets = this.data.targets;
    const grouped: Record<string, { morning: any[]; noon: any[]; evening: any[] }> = {};

    allRecords.forEach((r) => {
      const d = parseSafeDate(r.measured_at);
      const dateKey = formatDateKey(d);
      const hour = d.getHours();

      if (!grouped[dateKey]) {
        grouped[dateKey] = { morning: [], noon: [], evening: [] };
      }

      // Morning: 04:00-10:59, Noon: 11:00-15:59, Evening/Night: 16:00-03:59
      if (hour >= 4 && hour < 11) {
        grouped[dateKey].morning.push(r);
      } else if (hour >= 11 && hour < 16) {
        grouped[dateKey].noon.push(r);
      } else {
        grouped[dateKey].evening.push(r);
      }
    });

    const calcSlot = (arr: any[]) => {
      if (arr.length === 0) {
        return {
          sys: '-',
          dia: '-',
          hr: '-',
          sysClass: '',
          diaClass: '',
        };
      }
      const sys = Math.round(arr.reduce((acc, cur) => acc + Number(cur.systolic || 0), 0) / arr.length);
      const dia = Math.round(arr.reduce((acc, cur) => acc + Number(cur.diastolic || 0), 0) / arr.length);
      const hr = averageHeartRate(arr);

      const sysClass = sys < targets.sysLow ? 'hypo' : sys >= targets.sysHigh ? 'abnormal' : '';
      const diaClass = dia < targets.diaLow ? 'hypo' : dia >= targets.diaHigh ? 'abnormal' : '';

      return {
        sys: String(sys),
        dia: String(dia),
        hr: hr !== null ? String(hr) : '-',
        sysClass,
        diaClass,
      };
    };

    return Object.keys(grouped)
      .sort((a, b) => b.localeCompare(a))
      .map((date) => {
        const dayData = grouped[date];
        const [, month, day] = date.split('-');
        return {
          date,
          dateLabel: `${parseInt(month, 10)}-${parseInt(day, 10)}`,
          morning: calcSlot(dayData.morning),
          noon: calcSlot(dayData.noon),
          evening: calcSlot(dayData.evening),
        };
      });
  },
});
