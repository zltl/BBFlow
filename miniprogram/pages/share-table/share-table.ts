import { API_ENDPOINTS } from '../../config';
import {
  averageHeartRate,
  BPTargets,
  formatDateKey,
  parseSafeDate,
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

const A4_WIDTH_MM = 210;
const A4_HEIGHT_MM = 297;
const RATIO = A4_HEIGHT_MM / A4_WIDTH_MM;

// Fixed logical A4 point coordinate system (595 x 842 pt)
const DESIGN_W = 595;
const DESIGN_H = 842;
const EXPORT_SCALE = 3; // 1785 x 2526 px — crisp A4 printing within WeChat canvas limits

interface SlotAvg {
  sys: number;
  dia: number;
  hr: number | null;
}

interface DailyRow {
  date: string;
  morning: SlotAvg | null;
  noon: SlotAvg | null;
  evening: SlotAvg | null;
}

interface ReportSummary {
  recordCount: number;
  targetRateText: string;
  morningAvgText: string;
  eveningAvgText: string;
  avgHrText: string;
  avgPpText: string;
}

interface MedStripItem {
  name: string;
  brand_name?: string;
  dosage?: string;
  frequency?: string;
  adherence_rate?: number;
}

Page({
  data: {
    elderMode: false,
    privacyConsented: false,
    canvasWidth: 320,
    canvasHeight: 453,
    activeProfileName: '本人',
    targetLabel: '<135/85 mmHg',
    isLoading: false,
    loadError: '',
    tempFilePath: '',
  },

  _activeProfile: null as ProfileItem | null,
  _targets: { sysHigh: 135, diaHigh: 85, sysLow: 90, diaLow: 60 } as BPTargets,

  onLoad() {
    const sysInfo = wx.getSystemInfoSync();
    const screenWidth = sysInfo.windowWidth;
    const canvasWidth = Math.max(280, screenWidth - 32);
    const canvasHeight = Math.round(canvasWidth * RATIO);

    this.setData({
      elderMode: isElderMode(),
      canvasWidth,
      canvasHeight,
    });
  },

  async onShow() {
    const consented = hasPrivacyConsent();
    this.setData({
      elderMode: isElderMode(),
      privacyConsented: consented,
    });
    if (!consented) {
      return;
    }
    await this.syncProfile();
    this.loadData();
  },

  async onRequestConsent() {
    const agreed = await requestPrivacyConsent('生成门诊复诊报告');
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
    this.loadData();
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
    this.applyProfile(profile);
  },

  applyProfile(profile: ProfileItem | null) {
    this._activeProfile = profile;
    const targets = getProfileTargets(profile);
    this._targets = targets;
    this.setData({
      activeProfileName: profile?.display_name || '本人',
      targetLabel: `<${targets.sysHigh}/${targets.diaHigh} mmHg`,
      tempFilePath: '',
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
        this.loadData();
      },
    });
  },

  async loadData() {
    if (!wx.getStorageSync('token')) {
      this.setData({ loadError: '请先登录后再生成报告' });
      return;
    }

    const profileId = this._activeProfile?.id || 0;
    const profileQuery = profileId > 0 ? `profile_id=${profileId}` : '';
    const ampProfile = profileQuery ? `&${profileQuery}` : '';
    const qProfile = profileQuery ? `?${profileQuery}` : '';

    this.setData({ isLoading: true, loadError: '', tempFilePath: '' });
    wx.showLoading({ title: '正在生成复诊报告...' });

    try {
      const [recordsRes, insightsRes, medsRes, adherenceRes] = await Promise.all([
        request<{ data: any[] }>({
          url: `${API_ENDPOINTS.RECORDS}?days=30&limit=500${ampProfile}`,
          method: 'GET',
          showError: false,
        }),
        request<any>({
          url: `${API_ENDPOINTS.INSIGHTS}?days=30${ampProfile}`,
          method: 'GET',
          showError: false,
        }).catch(() => null),
        request<{ data: any[] }>({
          url: `${API_ENDPOINTS.MEDICATIONS}${qProfile}`,
          method: 'GET',
          showError: false,
        }).catch(() => ({ data: [] })),
        request<{ data: any[] }>({
          url: `${API_ENDPOINTS.MEDICATION_ADHERENCE}?days=30${ampProfile}`,
          method: 'GET',
          showError: false,
        }).catch(() => ({ data: [] })),
      ]);

      const now = new Date();
      const startTime = now.getTime() - 30 * 24 * 60 * 60 * 1000;
      const records = (Array.isArray(recordsRes?.data) ? recordsRes.data : [])
        .filter((r) => parseSafeDate(r.measured_at).getTime() >= startTime)
        .sort(
          (a, b) =>
            parseSafeDate(a.measured_at).getTime() - parseSafeDate(b.measured_at).getTime()
        );

      const dailyRows = this.processRecords(records);
      const summary = this.buildSummary(records, insightsRes);
      const activeMeds = this.buildMedicationList(medsRes?.data || [], adherenceRes?.data || []);

      this.drawReport(dailyRows, summary, activeMeds);
    } catch (err) {
      console.error('Failed to generate clinic report', err);
      this.setData({ loadError: '复诊报告生成失败，点此重试' });
      wx.showToast({ title: '加载失败', icon: 'none' });
    } finally {
      this.setData({ isLoading: false });
      wx.hideLoading();
    }
  },

  processRecords(records: any[]): DailyRow[] {
    const grouped: Record<string, { morning: any[]; noon: any[]; evening: any[] }> = {};

    const now = new Date();
    for (let i = 29; i >= 0; i--) {
      const d = new Date(now.getTime() - i * 24 * 60 * 60 * 1000);
      const dateStr = formatDateKey(d);
      grouped[dateStr] = { morning: [], noon: [], evening: [] };
    }

    records.forEach((r) => {
      const d = parseSafeDate(r.measured_at);
      const dateStr = formatDateKey(d);
      const hour = d.getHours();

      if (!grouped[dateStr]) return;

      // Morning: 04:00-10:59, Noon: 11:00-15:59, Evening/Night: 16:00-23:59 & 00:00-03:59
      if (hour >= 4 && hour < 11) {
        grouped[dateStr].morning.push(r);
      } else if (hour >= 11 && hour < 16) {
        grouped[dateStr].noon.push(r);
      } else {
        grouped[dateStr].evening.push(r);
      }
    });

    const calcAvg = (arr: any[]): SlotAvg | null => {
      if (arr.length === 0) return null;
      const sys = Math.round(arr.reduce((acc, cur) => acc + Number(cur.systolic || 0), 0) / arr.length);
      const dia = Math.round(arr.reduce((acc, cur) => acc + Number(cur.diastolic || 0), 0) / arr.length);
      const hr = averageHeartRate(arr);
      return { sys, dia, hr };
    };

    return Object.keys(grouped)
      .sort()
      .map((date) => ({
        date,
        morning: calcAvg(grouped[date].morning),
        noon: calcAvg(grouped[date].noon),
        evening: calcAvg(grouped[date].evening),
      }));
  },

  buildSummary(records: any[], insights: any): ReportSummary {
    const targets = this._targets;
    const count =
      insights && Number(insights.record_count) > 0
        ? Number(insights.record_count)
        : records.length;

    if (count === 0) {
      return {
        recordCount: 0,
        targetRateText: '--',
        morningAvgText: '--',
        eveningAvgText: '--',
        avgHrText: '--',
        avgPpText: '--',
      };
    }

    // Target rate
    let targetRate =
      insights && insights.target_rate !== undefined && insights.target_rate !== null
        ? Math.round(Number(insights.target_rate))
        : null;
    if (targetRate === null && records.length > 0) {
      const ok = records.filter(
        (r) =>
          r.systolic >= targets.sysLow &&
          r.systolic < targets.sysHigh &&
          r.diastolic >= targets.diaLow &&
          r.diastolic < targets.diaHigh
      ).length;
      targetRate = Math.round((ok / records.length) * 100);
    }

    // Morning & Evening averages
    const insMSys = Math.round(Number(insights?.morning_avg_sys || 0));
    const insMDia = Math.round(Number(insights?.morning_avg_dia || 0));
    const insESys = Math.round(Number(insights?.evening_avg_sys || 0));
    const insEDia = Math.round(Number(insights?.evening_avg_dia || 0));

    let morningAvgText = '--';
    if (insMSys > 0 && insMDia > 0) {
      morningAvgText = `${insMSys}/${insMDia}`;
    } else {
      const mRecs = records.filter((r) => {
        const h = parseSafeDate(r.measured_at).getHours();
        return h >= 5 && h < 11;
      });
      if (mRecs.length > 0) {
        const ms = Math.round(mRecs.reduce((s, r) => s + r.systolic, 0) / mRecs.length);
        const md = Math.round(mRecs.reduce((s, r) => s + r.diastolic, 0) / mRecs.length);
        morningAvgText = `${ms}/${md}`;
      }
    }

    let eveningAvgText = '--';
    if (insESys > 0 && insEDia > 0) {
      eveningAvgText = `${insESys}/${insEDia}`;
    } else {
      const eRecs = records.filter((r) => {
        const h = parseSafeDate(r.measured_at).getHours();
        return h >= 18 && h < 24;
      });
      if (eRecs.length > 0) {
        const es = Math.round(eRecs.reduce((s, r) => s + r.systolic, 0) / eRecs.length);
        const ed = Math.round(eRecs.reduce((s, r) => s + r.diastolic, 0) / eRecs.length);
        eveningAvgText = `${es}/${ed}`;
      }
    }

    // Avg HR (strictly null-safe)
    const insHR = Math.round(Number(insights?.avg_heart_rate || 0));
    const calcHR = averageHeartRate(records);
    const hrVal = insHR > 0 ? insHR : calcHR;
    const avgHrText = hrVal !== null && hrVal > 0 ? `${hrVal} 次/分` : '--';

    // Avg pulse pressure
    const insPP = Math.round(Number(insights?.avg_pulse_pressure || 0));
    let ppVal = insPP;
    if (ppVal <= 0 && records.length > 0) {
      const avgSys = records.reduce((s, r) => s + r.systolic, 0) / records.length;
      const avgDia = records.reduce((s, r) => s + r.diastolic, 0) / records.length;
      ppVal = Math.round(avgSys - avgDia);
    }
    const avgPpText = ppVal > 0 ? `${ppVal} mmHg` : '--';

    return {
      recordCount: count,
      targetRateText: targetRate !== null ? `${targetRate}%` : '--',
      morningAvgText,
      eveningAvgText,
      avgHrText,
      avgPpText,
    };
  },

  buildMedicationList(meds: any[], adherence: any[]): MedStripItem[] {
    const adherenceById: Record<number, number> = {};
    (Array.isArray(adherence) ? adherence : []).forEach((a) => {
      if (a && a.medication_id) {
        adherenceById[Number(a.medication_id)] = Math.round(Number(a.adherence_rate || 0));
      }
    });

    return (Array.isArray(meds) ? meds : [])
      .filter((m) => m && m.is_active !== false)
      .map((m) => ({
        name: String(m.name || ''),
        brand_name: String(m.brand_name || ''),
        dosage: String(m.dosage || ''),
        frequency: String(m.frequency || ''),
        adherence_rate: adherenceById[Number(m.id)],
      }));
  },

  drawReport(rows: DailyRow[], summary: ReportSummary, meds: MedStripItem[]) {
    const query = wx.createSelectorQuery();
    query
      .select('#a4Canvas')
      .fields({ node: true, size: true })
      .exec((res) => {
        if (!res[0] || !res[0].node) return;

        const canvas = res[0].node;
        const ctx = canvas.getContext('2d');
        const targets = this._targets;
        const displayName = this.data.activeProfileName || '本人';
        const todayStr = formatDateKey(new Date());

        canvas.width = DESIGN_W * EXPORT_SCALE;
        canvas.height = DESIGN_H * EXPORT_SCALE;
        ctx.scale(EXPORT_SCALE, EXPORT_SCALE);

        // Background
        ctx.fillStyle = '#ffffff';
        ctx.fillRect(0, 0, DESIGN_W, DESIGN_H);

        const marginX = 24;
        const contentW = DESIGN_W - marginX * 2; // 547

        // ========== 1. Header ==========
        ctx.fillStyle = '#111827';
        ctx.font = 'bold 16px sans-serif';
        ctx.textAlign = 'center';
        ctx.textBaseline = 'middle';
        ctx.fillText(`《${displayName} 近30天门诊血压与用药报告》`, DESIGN_W / 2, 28);

        ctx.fillStyle = '#475569';
        ctx.font = '10px sans-serif';
        ctx.fillText(
          `导出日期：${todayStr}   |   个人控压目标：<${targets.sysHigh}/${targets.diaHigh} mmHg（偏低预警 <${targets.sysLow}/${targets.diaLow} mmHg）`,
          DESIGN_W / 2,
          48
        );

        ctx.strokeStyle = '#1677ff';
        ctx.lineWidth = 1.5;
        ctx.beginPath();
        ctx.moveTo(marginX, 60);
        ctx.lineTo(marginX + contentW, 60);
        ctx.stroke();

        // ========== 2. Summary Metric Bar ==========
        const sumY = 68;
        const sumH = 46;
        const summaryItems = [
          { label: '记录次数', val: `${summary.recordCount} 次`, color: '#111827' },
          { label: '达标率', val: summary.targetRateText, color: '#1677ff' },
          { label: '清晨平均', val: summary.morningAvgText, color: '#111827' },
          { label: '晚间平均', val: summary.eveningAvgText, color: '#111827' },
          { label: '平均心率', val: summary.avgHrText, color: '#111827' },
          { label: '平均脉压差', val: summary.avgPpText, color: '#111827' },
        ];
        const sumColW = contentW / summaryItems.length;

        ctx.fillStyle = '#f8fafc';
        ctx.fillRect(marginX, sumY, contentW, sumH);
        ctx.strokeStyle = '#cbd5e1';
        ctx.lineWidth = 0.8;
        ctx.strokeRect(marginX, sumY, contentW, sumH);

        summaryItems.forEach((item, idx) => {
          const cx = marginX + idx * sumColW + sumColW / 2;
          if (idx > 0) {
            ctx.beginPath();
            ctx.moveTo(marginX + idx * sumColW, sumY + 6);
            ctx.lineTo(marginX + idx * sumColW, sumY + sumH - 6);
            ctx.strokeStyle = '#e2e8f0';
            ctx.stroke();
          }
          ctx.fillStyle = '#64748b';
          ctx.font = '9px sans-serif';
          ctx.textAlign = 'center';
          ctx.fillText(item.label, cx, sumY + 14);

          ctx.fillStyle = item.color;
          ctx.font = 'bold 12px sans-serif';
          ctx.fillText(item.val, cx, sumY + 32);
        });

        // ========== 3. Current Medications Strip ==========
        const medY = 122;
        const medH = 50;
        ctx.fillStyle = '#f0f7ff';
        ctx.fillRect(marginX, medY, contentW, medH);
        ctx.strokeStyle = '#bfdbfe';
        ctx.lineWidth = 0.8;
        ctx.strokeRect(marginX, medY, contentW, medH);

        ctx.fillStyle = '#1e3a8a';
        ctx.font = 'bold 10px sans-serif';
        ctx.textAlign = 'left';
        ctx.fillText('当前用药方案与30天依从率', marginX + 10, medY + 13);

        ctx.fillStyle = '#1f2937';
        ctx.font = '9.5px sans-serif';
        if (meds.length === 0) {
          ctx.fillStyle = '#64748b';
          ctx.fillText('当前未登记在服降压药物', marginX + 10, medY + 32);
        } else {
          const medEntries = meds.map((m) => {
            const namePart = m.brand_name ? `${m.name}(${m.brand_name})` : m.name;
            const detail = [namePart, m.dosage, m.frequency].filter(Boolean).join(' ');
            const ratePart =
              m.adherence_rate !== undefined ? ` · 30天依从率 ${m.adherence_rate}%` : '';
            return `• ${detail}${ratePart}`;
          });

          // Wrap entries neatly into max 2 lines
          const lines: string[] = [];
          let currentLine = '';
          const maxLineW = contentW - 20;
          for (const entry of medEntries) {
            const candidate = currentLine ? `${currentLine}   ${entry}` : entry;
            if (ctx.measureText(candidate).width <= maxLineW) {
              currentLine = candidate;
            } else {
              if (currentLine) lines.push(currentLine);
              currentLine = entry;
            }
          }
          if (currentLine) lines.push(currentLine);

          const displayLines = lines.slice(0, 2);
          if (lines.length > 2) {
            displayLines[1] = `${displayLines[1].slice(0, 42)}... (共${meds.length}种)`;
          }
          displayLines.forEach((line, i) => {
            ctx.fillText(line, marginX + 10, medY + 28 + i * 14);
          });
        }

        // ========== 4. Daily Morning / Noon / Evening Table ==========
        const tableTop = 180;
        const headerH1 = 18;
        const headerH2 = 16;
        const tableBottom = 812;
        const rowHeight = (tableBottom - tableTop - headerH1 - headerH2) / rows.length;

        const colDateW = 67;
        const colSectionW = (contentW - colDateW) / 3;
        const colItemW = colSectionW / 3;

        // Header Row 1 background
        ctx.fillStyle = '#1677ff';
        ctx.fillRect(marginX, tableTop, contentW, headerH1);
        // Header Row 2 background
        ctx.fillStyle = '#e6f4ff';
        ctx.fillRect(marginX, tableTop + headerH1, contentW, headerH2);
        // Date cell merged header fill
        ctx.fillStyle = '#1677ff';
        ctx.fillRect(marginX, tableTop, colDateW, headerH1 + headerH2);

        ctx.strokeStyle = '#94a3b8';
        ctx.lineWidth = 0.7;
        ctx.textAlign = 'center';
        ctx.textBaseline = 'middle';

        // Date Header
        ctx.strokeRect(marginX, tableTop, colDateW, headerH1 + headerH2);
        ctx.fillStyle = '#ffffff';
        ctx.font = 'bold 10px sans-serif';
        ctx.fillText('日期', marginX + colDateW / 2, tableTop + (headerH1 + headerH2) / 2);

        let currentX = marginX + colDateW;
        ['早上 (04-11点)', '中午 (11-16点)', '晚/夜间 (16-04点)'].forEach((sectionTitle) => {
          ctx.strokeStyle = '#94a3b8';
          ctx.strokeRect(currentX, tableTop, colSectionW, headerH1);
          ctx.fillStyle = '#ffffff';
          ctx.font = 'bold 9.5px sans-serif';
          ctx.fillText(sectionTitle, currentX + colSectionW / 2, tableTop + headerH1 / 2);

          ['收缩压', '舒张压', '心率'].forEach((sub, subIdx) => {
            const sx = currentX + subIdx * colItemW;
            ctx.strokeStyle = '#bfdbfe';
            ctx.strokeRect(sx, tableTop + headerH1, colItemW, headerH2);
            ctx.fillStyle = '#1d4ed8';
            ctx.font = 'bold 9px sans-serif';
            ctx.fillText(sub, sx + colItemW / 2, tableTop + headerH1 + headerH2 / 2);
          });

          currentX += colSectionW;
        });

        // Data Rows
        let currentY = tableTop + headerH1 + headerH2;
        rows.forEach((row, rowIdx) => {
          const isEven = rowIdx % 2 === 1;
          ctx.fillStyle = isEven ? '#f8fafc' : '#ffffff';
          ctx.fillRect(marginX, currentY, contentW, rowHeight);

          currentX = marginX;

          // Date cell
          const [, month, day] = row.date.split('-');
          const dateLabel = `${parseInt(month, 10)}-${parseInt(day, 10)}`;
          ctx.strokeStyle = '#cbd5e1';
          ctx.lineWidth = 0.6;
          ctx.strokeRect(currentX, currentY, colDateW, rowHeight);
          ctx.fillStyle = '#334155';
          ctx.font = '9.5px sans-serif';
          ctx.fillText(dateLabel, currentX + colDateW / 2, currentY + rowHeight / 2);
          currentX += colDateW;

          // Morning, Noon, Evening slots
          [row.morning, row.noon, row.evening].forEach((slot) => {
            const drawValueCell = (
              x: number,
              text: string,
              tone: 'normal' | 'high' | 'hypo' | 'empty'
            ) => {
              if (tone === 'high') {
                ctx.fillStyle = '#fff1f0';
                ctx.fillRect(x, currentY, colItemW, rowHeight);
              } else if (tone === 'hypo') {
                ctx.fillStyle = '#f9f0ff';
                ctx.fillRect(x, currentY, colItemW, rowHeight);
              }
              ctx.strokeStyle = '#cbd5e1';
              ctx.lineWidth = 0.6;
              ctx.strokeRect(x, currentY, colItemW, rowHeight);

              if (tone === 'high') {
                ctx.fillStyle = '#cf1322';
                ctx.font = 'bold 10px sans-serif';
              } else if (tone === 'hypo') {
                ctx.fillStyle = '#722ed1';
                ctx.font = 'bold 10px sans-serif';
              } else if (tone === 'empty') {
                ctx.fillStyle = '#cbd5e1';
                ctx.font = '9px sans-serif';
              } else {
                ctx.fillStyle = '#1f2937';
                ctx.font = '9.5px sans-serif';
              }
              ctx.fillText(text, x + colItemW / 2, currentY + rowHeight / 2);
            };

            if (slot) {
              const sysTone =
                slot.sys < targets.sysLow
                  ? 'hypo'
                  : slot.sys >= targets.sysHigh
                    ? 'high'
                    : 'normal';
              const diaTone =
                slot.dia < targets.diaLow
                  ? 'hypo'
                  : slot.dia >= targets.diaHigh
                    ? 'high'
                    : 'normal';
              const hrText = slot.hr !== null && slot.hr > 0 ? String(slot.hr) : '-';
              const hrTone = slot.hr !== null && slot.hr > 0 ? 'normal' : 'empty';

              drawValueCell(currentX, String(slot.sys), sysTone);
              drawValueCell(currentX + colItemW, String(slot.dia), diaTone);
              drawValueCell(currentX + colItemW * 2, hrText, hrTone);
            } else {
              drawValueCell(currentX, '-', 'empty');
              drawValueCell(currentX + colItemW, '-', 'empty');
              drawValueCell(currentX + colItemW * 2, '-', 'empty');
            }

            currentX += colSectionW;
          });

          currentY += rowHeight;
        });

        // Bold vertical period separators + outer border
        ctx.strokeStyle = '#64748b';
        ctx.lineWidth = 1;
        ctx.strokeRect(marginX, tableTop, contentW, currentY - tableTop);
        [
          marginX + colDateW,
          marginX + colDateW + colSectionW,
          marginX + colDateW + colSectionW * 2,
        ].forEach((sepX) => {
          ctx.beginPath();
          ctx.moveTo(sepX, tableTop);
          ctx.lineTo(sepX, currentY);
          ctx.stroke();
        });

        // ========== 5. Footer ==========
        ctx.textAlign = 'left';
        ctx.font = '8.5px sans-serif';
        ctx.fillStyle = '#64748b';
        ctx.fillText(
          '图例：红字=超出个人目标  紫字=偏低预警  "-"=未测或未录心率',
          marginX,
          827
        );

        ctx.textAlign = 'right';
        ctx.fillStyle = '#94a3b8';
        ctx.fillText('仅供门诊参考，不构成医疗诊断 · 由「安压宝」生成', marginX + contentW, 827);
      });
  },

  previewCanvasImage() {
    this.getCanvasTempFile().then((filePath) => {
      wx.previewImage({
        urls: [filePath],
        current: filePath,
      });
    });
  },

  async onSaveImage() {
    if (!(await this.ensureConsent('保存复诊报告图片到相册'))) return;
    this.getCanvasTempFile().then((filePath) => {
      wx.saveImageToPhotosAlbum({
        filePath,
        success: () => {
          wx.showToast({ title: '已保存到相册', icon: 'success' });
        },
        fail: (err) => {
          if (err.errMsg && err.errMsg.includes('auth')) {
            wx.showModal({
              title: '需要相册权限',
              content: '请允许保存复诊报告图片到手机相册',
              success: (modalRes) => {
                if (modalRes.confirm) wx.openSetting();
              },
            });
          } else {
            wx.showToast({ title: '保存失败，请重试', icon: 'none' });
          }
        },
      });
    });
  },

  onShareImage() {
    const fileName = `${this.data.activeProfileName || '血压'}近30天门诊复诊报告.jpg`;
    this.getCanvasTempFile().then((filePath) => {
      if (wx.canIUse('shareFileMessage')) {
        wx.shareFileMessage({
          filePath,
          fileName,
          fail: () => {
            wx.previewImage({ urls: [filePath], current: filePath });
          },
        });
      } else {
        wx.previewImage({ urls: [filePath], current: filePath });
      }
    });
  },

  async onPrint() {
    if (!(await this.ensureConsent('保存复诊报告图片用于打印'))) return;
    this.getCanvasTempFile().then((filePath) => {
      wx.showModal({
        title: '打印说明',
        content: '报告已按标准 A4 比例高清排版。请先保存到手机相册，使用相册打印功能或发到电脑直接打印即可。',
        confirmText: '保存图片',
        cancelText: '取消',
        success: (res) => {
          if (!res.confirm) return;
          wx.saveImageToPhotosAlbum({
            filePath,
            success: () => {
              wx.showToast({ title: '已保存，可前往相册打印', icon: 'none', duration: 2200 });
            },
            fail: (err) => {
              if (err.errMsg && err.errMsg.includes('auth')) {
                wx.showModal({
                  title: '需要相册权限',
                  content: '需要您授权保存图片到相册',
                  success: (modalRes) => {
                    if (modalRes.confirm) wx.openSetting();
                  },
                });
              }
            },
          });
        },
      });
    });
  },

  getCanvasTempFile(): Promise<string> {
    return new Promise((resolve, reject) => {
      if (this.data.tempFilePath) {
        resolve(this.data.tempFilePath);
        return;
      }

      const query = wx.createSelectorQuery();
      query
        .select('#a4Canvas')
        .fields({ node: true, size: true })
        .exec((res) => {
          if (!res[0] || !res[0].node) {
            reject(new Error('Canvas not ready'));
            return;
          }
          const canvas = res[0].node;
          wx.canvasToTempFilePath({
            canvas,
            fileType: 'jpg',
            quality: 0.95,
            success: (result) => {
              this.setData({ tempFilePath: result.tempFilePath });
              resolve(result.tempFilePath);
            },
            fail: reject,
          });
        });
    });
  },
});
