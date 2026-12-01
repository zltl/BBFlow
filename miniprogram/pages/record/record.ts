import { API_ENDPOINTS } from '../../config';
import {
  BPLevelInfo,
  evaluateBP,
  formatDateKey,
  formatDateTime,
  formatTimeHM,
  parseSafeDate,
  parseTags,
} from '../../utils/bp';
import { generateIdempotencyKey } from '../../utils/idempotency';
import {
  enqueueOfflineRecord,
  getOfflineQueueCount,
  syncOfflineQueue,
} from '../../utils/offline';
import { isQuotaError, showQuotaNotice } from '../../utils/quota';
import {
  hasDismissedPrivacyThisSession,
  hasPrivacyConsent,
  openPrivacyPolicy,
  openUserAgreement,
  requestPrivacyConsent,
} from '../../utils/privacy';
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
import { uploadFile } from '../../utils/upload';

interface OCRRecognizeResponse {
  success: boolean;
  data?: {
    systolic?: number | null;
    diastolic?: number | null;
    heartRate?: number | null;
  };
  ocrLogId?: number;
  needsReview?: boolean;
  message?: string;
}

interface TodayMedSlotAPI {
  slot: string;
  status: 'pending' | 'taken' | 'skipped';
  log_id?: number;
  action_at?: string;
}

interface MedicationAPIItem {
  id: number;
  name: string;
  brand_name?: string;
  dosage?: string;
  frequency?: string;
  reminder_time?: string;
  schedule_times?: string[];
  is_active: boolean;
  today_slots?: TodayMedSlotAPI[];
}

interface TodayMedSlotView {
  key: string;
  medId: number;
  name: string;
  brandName: string;
  dosage: string;
  slot: string;
  status: 'pending' | 'taken' | 'skipped';
  logId: number;
  actionTimeText: string;
}

interface ServerEvaluation {
  level?: number;
  label?: string;
  color?: string;
  is_critical?: boolean;
  is_hypotension?: boolean;
  pulse_pressure?: number;
  high_pulse_pressure?: boolean;
  advice?: string;
}

interface FeedbackCardData {
  systolic: number;
  diastolic: number;
  heartRate: number | null;
  levelText: string;
  color: string;
  bgColor: string;
  advice: string;
  pulsePressure: number;
  highPulsePressure: boolean;
  isCritical: boolean;
  isHypotension: boolean;
  isOfflineQueued: boolean;
  emergencyPhone: string;
}

const DEFAULT_TAGS = [
  '清晨空腹',
  '服药前',
  '服药后',
  '睡前',
  '熬夜/压力',
  '运动后',
  '饮酒/偏咸',
  '感觉不适',
];

let retestTimer: number | null = null;

function clearRetestTimer(): void {
  if (retestTimer !== null) {
    clearInterval(retestTimer);
    retestTimer = null;
  }
}

function formatCountdown(seconds: number): string {
  const safe = Math.max(0, Math.floor(seconds));
  const m = Math.floor(safe / 60);
  const s = safe % 60;
  return `${m < 10 ? `0${m}` : m}:${s < 10 ? `0${s}` : s}`;
}

function getRoleBadge(role?: string): string {
  if (role === 'viewer') return '仅查看';
  if (role === 'manager') return '协助管理';
  return '';
}

function formatActionTime(raw?: string | null): string {
  const s = String(raw || '').trim();
  if (!s) return '';
  if (/^\d{1,2}:\d{2}$/.test(s)) return s;
  return formatTimeHM(s);
}

Page({
  data: {
    elderMode: false,
    privacyConsented: false,

    // Profile context
    activeProfile: null as ProfileItem | null,
    ownProfiles: [] as ProfileItem[],
    caredProfiles: [] as ProfileItem[],
    activeProfileName: '本人',
    activeProfileRoleBadge: '',
    activeProfileTargetText: '目标 <135/85',
    canWrite: true,
    isViewer: false,
    viewerLatestBPText: '',
    viewerLatestTimeText: '',

    // Offline / network
    networkOffline: false,
    offlineQueueCount: 0,
    syncingOffline: false,

    // BP form (native system numeric keyboard, empty by default)
    editingId: 0,
    systolic: '',
    diastolic: '',
    heartRate: '',
    arm: 'unknown' as 'unknown' | 'left' | 'right',
    date: '',
    time: '',
    tags: DEFAULT_TAGS,
    selectedTags: {} as Record<string, boolean>,
    note: '',
    isSaving: false,

    // Live BP feedback & smart swap
    needsSwap: false,
    liveEval: null as BPLevelInfo | null,

    // OCR state (photo kept for comparison, zero technical jargon)
    ocrPhotoPath: '',
    ocrLogId: null as number | null,
    ocrNeedsReview: false,
    ocrHintText: '',
    ocrOriginal: null as null | { systolic: number | null; diastolic: number | null; heartRate: number | null },

    // Post-save feedback modal + 5-minute rest countdown
    feedbackVisible: false,
    feedbackData: null as FeedbackCardData | null,
    retestSeconds: 0,
    retestRunning: false,
    retestDisplay: '05:00',

    // Today's medication check-in card
    medsLoading: false,
    todayMedSlots: [] as TodayMedSlotView[],
    todayMedTaken: 0,
    todayMedTotal: 0,
    subscribeTemplateId: '',
    medRemindersEnabled: false,
    subscribeQuota: 0,
  },

  onLoad(options: Record<string, string>) {
    this.resetDateTimeToNow();

    const editId = Number(options?.editId || 0);
    if (editId > 0 && hasPrivacyConsent()) {
      this.loadRecordForEdit(editId);
    }
  },

  onShow() {
    const elder = isElderMode();
    const consented = hasPrivacyConsent();
    const offline = consented && !!wx.getStorageSync('network_offline') && !wx.getStorageSync('token');
    const queueCount = getOfflineQueueCount();
    this.setData({
      elderMode: elder,
      privacyConsented: consented,
      networkOffline: offline,
      offlineQueueCount: queueCount,
    });

    if (!consented) {
      if (!hasDismissedPrivacyThisSession()) {
        wx.nextTick(() => {
          if (!hasPrivacyConsent() && !hasDismissedPrivacyThisSession()) {
            requestPrivacyConsent();
          }
        });
      }
      return;
    }

    // If app launched with a care invite code, take user to Family page
    const pendingCareCode = wx.getStorageSync('pending_care_code');
    if (pendingCareCode) {
      wx.removeStorageSync('pending_care_code');
      wx.navigateTo({
        url: `/pages/family/index?careCode=${encodeURIComponent(String(pendingCareCode))}`,
      });
      return;
    }

    // Handle pending edit jump from history/trend
    const pendingEdit = Number(wx.getStorageSync('pending_edit_record_id') || 0);
    if (pendingEdit > 0) {
      wx.removeStorageSync('pending_edit_record_id');
      this.loadRecordForEdit(pendingEdit);
    } else if (!this.data.editingId && !this.data.systolic && !this.data.diastolic && !this.data.ocrPhotoPath) {
      this.resetDateTimeToNow();
    }

    // Immediately reflect cached profile while fetching fresh server profiles
    const cachedProfile = getActiveProfile();
    const cachedBundle = getCachedProfilesBundle();
    if (cachedProfile) {
      this.applyActiveProfileState(cachedProfile, cachedBundle.ownProfiles, cachedBundle.caredProfiles);
    }

    this.refreshWorkspaceData();
  },

  onUnload() {
    clearRetestTimer();
  },

  resetDateTimeToNow() {
    const now = new Date();
    this.setData({
      date: formatDateKey(now),
      time: formatTimeHM(now),
    });
  },

  applyActiveProfileState(
    profile: ProfileItem | null,
    ownProfiles: ProfileItem[],
    caredProfiles: ProfileItem[]
  ) {
    const isViewer = !!profile && profile.role === 'viewer';
    const targets = getProfileTargets(profile);
    const latest = profile?.latest_bp;
    const viewerLatestBPText = latest
      ? `${latest.systolic}/${latest.diastolic} mmHg${latest.heart_rate ? ` · 心率 ${latest.heart_rate}` : ''}`
      : '暂无近期测量记录';
    const viewerLatestTimeText = latest?.measured_at ? formatDateTime(latest.measured_at) : '';

    this.setData({
      activeProfile: profile,
      ownProfiles,
      caredProfiles,
      activeProfileName: profile?.display_name || '本人',
      activeProfileRoleBadge: getRoleBadge(profile?.role),
      activeProfileTargetText: `目标 <${targets.sysHigh}/${targets.diaHigh}`,
      canWrite: !isViewer,
      isViewer,
      viewerLatestBPText,
      viewerLatestTimeText,
    });
    this.recomputeLiveEval();
  },

  async refreshWorkspaceData() {
    if (!hasPrivacyConsent()) return;
    try {
      if (!wx.getStorageSync('token')) {
        await ensureLogin();
      }
      const { ownProfiles, caredProfiles, activeProfile } = await fetchAndSyncProfiles();
      this.applyActiveProfileState(activeProfile, ownProfiles, caredProfiles);
      this.setData({ networkOffline: false });
      await Promise.all([
        this.loadTodayMedications(activeProfile?.id || 0),
        this.loadReminderPrefsSilent(),
      ]);
    } catch {
      const activeId = this.data.activeProfile?.id || 0;
      this.loadTodayMedications(activeId).catch(() => {});
    }
  },

  async loadReminderPrefsSilent() {
    try {
      const res: any = await request({
        url: API_ENDPOINTS.REMINDER_PREFS,
        method: 'GET',
        showError: false,
      });
      this.setData({
        subscribeTemplateId: res?.template_id || '',
        medRemindersEnabled: !!res?.med_reminders_enabled,
        subscribeQuota: Number(res?.subscribe_quota || 0),
      });
    } catch {
      // ignore
    }
  },

  async loadTodayMedications(profileId: number) {
    this.setData({ medsLoading: true });
    try {
      const query = profileId > 0 ? `?profile_id=${profileId}` : '';
      const res = await request<{ data?: MedicationAPIItem[] }>({
        url: `${API_ENDPOINTS.MEDICATIONS}${query}`,
        method: 'GET',
        showError: false,
      });

      const activeMeds = (res?.data || []).filter((m) => m.is_active);
      const slots: TodayMedSlotView[] = [];
      let takenCount = 0;

      for (const med of activeMeds) {
        const medSlots: TodayMedSlotAPI[] =
          Array.isArray(med.today_slots) && med.today_slots.length > 0
            ? med.today_slots
            : (Array.isArray(med.schedule_times) && med.schedule_times.length > 0
                ? med.schedule_times
                : [med.reminder_time || '08:00']
              ).map((s) => ({ slot: s, status: 'pending' as const }));

        for (const st of medSlots) {
          if (st.status === 'taken') takenCount += 1;
          slots.push({
            key: `${med.id}-${st.slot}`,
            medId: med.id,
            name: med.name,
            brandName: med.brand_name || '',
            dosage: med.dosage || '',
            slot: st.slot || '08:00',
            status: st.status || 'pending',
            logId: Number(st.log_id || 0),
            actionTimeText: formatActionTime(st.action_at),
          });
        }
      }

      // Sort by slot time ascending so morning meds show first
      slots.sort((a, b) => a.slot.localeCompare(b.slot));

      this.setData({
        todayMedSlots: slots,
        todayMedTaken: takenCount,
        todayMedTotal: slots.length,
      });
    } catch {
      // keep previous list if offline
    } finally {
      this.setData({ medsLoading: false });
    }
  },

  onSwitchProfileTap() {
    const allProfiles = [...this.data.ownProfiles, ...this.data.caredProfiles];
    // WeChat showActionSheet supports at most 6 items
    const visibleProfiles = allProfiles.slice(0, 5);
    const activeId = this.data.activeProfile?.id || 0;

    const itemList = visibleProfiles.map((p) => {
      const roleNote = p.role === 'viewer' ? '（仅查看）' : p.role === 'manager' ? '（协助管理）' : '';
      const mark = p.id === activeId ? '✓ ' : '';
      return `${mark}${p.display_name}${roleNote}`;
    });
    itemList.push('👨‍👩‍👧 管理家庭成员与亲情守护');

    wx.showActionSheet({
      itemList,
      success: (res) => {
        const idx = res.tapIndex;
        if (idx === itemList.length - 1) {
          wx.navigateTo({ url: '/pages/family/index' });
          return;
        }
        const chosen = visibleProfiles[idx];
        if (!chosen) return;
        setActiveProfile(chosen);
        this.applyActiveProfileState(chosen, this.data.ownProfiles, this.data.caredProfiles);
        this.loadTodayMedications(chosen.id);
        wx.showToast({ title: `已切换：${chosen.display_name}`, icon: 'none' });
      },
    });
  },

  switchBackToOwnProfile() {
    const ownDefault =
      this.data.ownProfiles.find((p) => p.is_default) || this.data.ownProfiles[0];
    if (ownDefault) {
      setActiveProfile(ownDefault);
      this.applyActiveProfileState(ownDefault, this.data.ownProfiles, this.data.caredProfiles);
      this.loadTodayMedications(ownDefault.id);
      wx.showToast({ title: `已切回：${ownDefault.display_name}`, icon: 'none' });
    } else {
      wx.navigateTo({ url: '/pages/family/index' });
    }
  },

  goToFamily() {
    wx.navigateTo({ url: '/pages/family/index' });
  },

  goToTrend() {
    this.closeFeedbackModal();
    wx.switchTab({ url: '/pages/trend/trend' });
  },

  goToGuide() {
    wx.navigateTo({ url: '/pages/guide/guide' });
  },

  goToMedications() {
    wx.navigateTo({ url: '/pages/medications/index' });
  },

  openUserAgreement() {
    openUserAgreement();
  },

  openPrivacyPolicy() {
    openPrivacyPolicy();
  },

  async onTapPrivacyConsent() {
    const agreed = await requestPrivacyConsent('同步账号并保存健康数据');
    if (agreed) {
      await this.onPrivacyAgreed();
    }
  },

  async onPrivacyAgreed() {
    this.setData({ privacyConsented: true });
    if (!wx.getStorageSync('token')) {
      await ensureLogin();
    }
    const pendingCareCode = wx.getStorageSync('pending_care_code');
    if (pendingCareCode) {
      wx.removeStorageSync('pending_care_code');
      wx.navigateTo({
        url: `/pages/family/index?careCode=${encodeURIComponent(String(pendingCareCode))}`,
      });
      return;
    }
    await this.refreshWorkspaceData();
    const queueCount = getOfflineQueueCount();
    this.setData({ offlineQueueCount: queueCount });
    if (queueCount > 0) {
      this.onSyncOfflineTap();
    }
  },

  onPrivacyDisagreed() {
    this.setData({ privacyConsented: false });
  },

  async ensureConsentForAction(reason: string): Promise<boolean> {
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

  async retryLogin() {
    if (!(await this.ensureConsentForAction('连接网络并同步数据'))) return;
    const app = getApp<IAppOption>();
    if (app && typeof app.doLogin === 'function') {
      app.doLogin();
    }
    setTimeout(() => {
      const offline = !!wx.getStorageSync('network_offline') && !wx.getStorageSync('token');
      this.setData({ networkOffline: offline });
      if (!offline) {
        wx.showToast({ title: '已恢复连接', icon: 'success' });
        this.refreshWorkspaceData();
        this.onSyncOfflineTap();
      }
    }, 1500);
  },

  async onSyncOfflineTap() {
    if (!(await this.ensureConsentForAction('上传本地暂存的血压记录'))) return;
    if (this.data.syncingOffline) return;
    this.setData({ syncingOffline: true });
    try {
      const { synced, remaining } = await syncOfflineQueue();
      this.setData({ offlineQueueCount: remaining });
      if (synced > 0) {
        wx.showToast({ title: `已上传 ${synced} 条记录`, icon: 'success' });
      } else if (remaining > 0) {
        wx.showToast({ title: '暂未联网，稍后将自动上传', icon: 'none' });
      }
    } finally {
      this.setData({ syncingOffline: false });
    }
  },

  async loadRecordForEdit(id: number) {
    try {
      const res = await request<{ data: any }>({
        url: `${API_ENDPOINTS.RECORDS}/${id}`,
        method: 'GET',
      });
      const item = res?.data;
      if (!item) return;

      const measured = parseSafeDate(item.measured_at);
      const parsedTags = parseTags(item.tags);
      const selectedTags: Record<string, boolean> = {};
      const nextTags = [...this.data.tags];
      parsedTags.forEach((t) => {
        selectedTags[t] = true;
        if (!nextTags.includes(t)) nextTags.push(t);
      });

      this.setData({
        editingId: id,
        systolic: String(item.systolic || ''),
        diastolic: String(item.diastolic || ''),
        heartRate: item.heart_rate && Number(item.heart_rate) > 0 ? String(item.heart_rate) : '',
        arm: item.arm === 'left' || item.arm === 'right' ? item.arm : 'unknown',
        date: formatDateKey(measured),
        time: formatTimeHM(measured),
        tags: nextTags,
        selectedTags,
        note: item.note || '',
        ocrPhotoPath: '',
        ocrLogId: null,
        ocrHintText: '',
        ocrOriginal: null,
      });
      this.recomputeLiveEval();
      wx.setNavigationBarTitle({ title: '编辑记录' });
    } catch (error) {
      console.error('Failed to load record for edit', error);
      wx.showToast({ title: '加载记录失败', icon: 'none' });
    }
  },

  cancelEdit() {
    this.resetFormState();
    wx.showToast({ title: '已取消编辑', icon: 'none' });
  },

  resetFormState() {
    this.setData({
      editingId: 0,
      systolic: '',
      diastolic: '',
      heartRate: '',
      selectedTags: {},
      note: '',
      needsSwap: false,
      liveEval: null,
      ocrPhotoPath: '',
      ocrLogId: null,
      ocrNeedsReview: false,
      ocrHintText: '',
      ocrOriginal: null,
    });
    this.resetDateTimeToNow();
    wx.setNavigationBarTitle({ title: '今日记录' });
  },

  recomputeLiveEval() {
    const sys = Number(this.data.systolic);
    const dia = Number(this.data.diastolic);
    const hasBoth = this.data.systolic.trim() !== '' && this.data.diastolic.trim() !== '';

    if (!hasBoth || !Number.isFinite(sys) || !Number.isFinite(dia)) {
      this.setData({ needsSwap: false, liveEval: null });
      return;
    }

    if (sys >= 30 && dia >= 30 && sys <= dia) {
      this.setData({ needsSwap: true, liveEval: null });
      return;
    }

    if (sys >= 60 && sys <= 300 && dia >= 30 && dia <= 200 && sys > dia) {
      const targets = getProfileTargets(this.data.activeProfile);
      const evalInfo = evaluateBP(sys, dia, targets);
      this.setData({ needsSwap: false, liveEval: evalInfo });
      return;
    }

    this.setData({ needsSwap: false, liveEval: null });
  },

  onSystolicInput(e: WechatMiniprogram.Input) {
    const val = String(e.detail.value || '').replace(/\D/g, '').slice(0, 3);
    this.setData({ systolic: val }, () => this.recomputeLiveEval());
  },

  onDiastolicInput(e: WechatMiniprogram.Input) {
    const val = String(e.detail.value || '').replace(/\D/g, '').slice(0, 3);
    this.setData({ diastolic: val }, () => this.recomputeLiveEval());
  },

  onHeartRateInput(e: WechatMiniprogram.Input) {
    const val = String(e.detail.value || '').replace(/\D/g, '').slice(0, 3);
    this.setData({ heartRate: val });
  },

  swapSysDia() {
    const prevSys = this.data.systolic;
    const prevDia = this.data.diastolic;
    this.setData(
      {
        systolic: prevDia,
        diastolic: prevSys,
      },
      () => {
        this.recomputeLiveEval();
        wx.showToast({ title: '已对调高压和低压', icon: 'none' });
      }
    );
  },

  selectArm(e: WechatMiniprogram.TouchEvent) {
    const value = e.currentTarget.dataset.arm as 'left' | 'right';
    const nextArm = this.data.arm === value ? 'unknown' : value;
    this.setData({ arm: nextArm });
  },

  bindDateChange(e: WechatMiniprogram.PickerChange) {
    this.setData({ date: e.detail.value as string });
  },

  bindTimeChange(e: WechatMiniprogram.PickerChange) {
    this.setData({ time: e.detail.value as string });
  },

  toggleTag(e: WechatMiniprogram.TouchEvent) {
    const tag = e.currentTarget.dataset.tag as string;
    const selectedTags = { ...this.data.selectedTags };
    if (selectedTags[tag]) {
      delete selectedTags[tag];
    } else {
      selectedTags[tag] = true;
    }
    this.setData({ selectedTags });
  },

  addCustomTag() {
    wx.showModal({
      title: '添加标签',
      placeholderText: '例如：午睡后、换新药',
      editable: true,
      success: (res) => {
        if (res.confirm && res.content) {
          const newTag = res.content.trim().slice(0, 12);
          if (newTag) {
            const nextTags = this.data.tags.includes(newTag)
              ? this.data.tags
              : [...this.data.tags, newTag];
            this.setData({
              tags: nextTags,
              selectedTags: { ...this.data.selectedTags, [newTag]: true },
            });
          }
        }
      },
    });
  },

  onNoteInput(e: WechatMiniprogram.Input) {
    this.setData({ note: e.detail.value });
  },

  previewOcrPhoto() {
    if (!this.data.ocrPhotoPath) return;
    wx.previewImage({
      urls: [this.data.ocrPhotoPath],
      current: this.data.ocrPhotoPath,
    });
  },

  async onOCRScan() {
    if (!(await this.ensureConsentForAction('拍照识别血压计屏幕'))) return;
    wx.chooseMedia({
      count: 1,
      mediaType: ['image'],
      sourceType: ['camera', 'album'],
      sizeType: ['compressed'],
      success: async (res) => {
        const tempFilePath = res.tempFiles[0]?.tempFilePath;
        if (!tempFilePath) return;

        // Immediately keep photo locally for side-by-side comparison
        this.setData({
          ocrPhotoPath: tempFilePath,
          ocrHintText: '正在识别血压计照片...',
        });

        wx.showLoading({ title: '正在识别...' });
        try {
          const result = await uploadFile<OCRRecognizeResponse>({
            url: API_ENDPOINTS.OCR_RECOGNIZE,
            filePath: tempFilePath,
            name: 'image',
            showError: false,
          });

          if (!result.success || !result.data) {
            this.setData({
              ocrHintText: '未识别到清晰数字，请对照照片手动输入下方数值',
            });
            wx.showToast({ title: result.message || '请对照照片手动输入', icon: 'none' });
            return;
          }

          const recSys = result.data.systolic;
          const recDia = result.data.diastolic;
          const recHR = result.data.heartRate;

          if (!recSys && !recDia && !recHR) {
            this.setData({
              ocrHintText: '未能识别到数字，请对照照片手动填入',
            });
            wx.showToast({ title: '请对照照片手动输入', icon: 'none' });
            return;
          }

          const nextSys = recSys && recSys > 0 ? String(recSys) : this.data.systolic;
          const nextDia = recDia && recDia > 0 ? String(recDia) : this.data.diastolic;
          const nextHR = recHR && recHR > 0 ? String(recHR) : '';

          this.setData(
            {
              systolic: nextSys,
              diastolic: nextDia,
              heartRate: nextHR,
              ocrLogId: result.ocrLogId || null,
              ocrNeedsReview: !!result.needsReview,
              ocrHintText: result.needsReview
                ? '已自动填入，部分数字不太确定，请对照照片核对，不准可直接改'
                : '已自动填入，请对照照片核对，不准可直接改',
              ocrOriginal: {
                systolic: recSys ?? null,
                diastolic: recDia ?? null,
                heartRate: recHR ?? null,
              },
            },
            () => this.recomputeLiveEval()
          );

          wx.showToast({ title: '已填入，请对照核对', icon: 'success' });
        } catch (error) {
          console.error('OCR scan failed', error);
          this.setData({
            ocrHintText: '拍照识别未成功，请对照上方照片手动输入数字',
          });
          if (isQuotaError(error)) {
            showQuotaNotice((error as any)?.message || (error as any)?.data?.message);
          } else {
            wx.showToast({ title: '识别未成功，可对照照片手动输入', icon: 'none' });
          }
        } finally {
          wx.hideLoading();
        }
      },
    });
  },

  submitOcrVerificationSilent(sysVal: number, diaVal: number, hrVal: number | null) {
    const ocrLogId = this.data.ocrLogId;
    if (!ocrLogId) return;

    const orig = this.data.ocrOriginal;
    const accepted =
      !!orig &&
      orig.systolic === sysVal &&
      orig.diastolic === diaVal &&
      (orig.heartRate ?? null) === hrVal;

    request({
      url: API_ENDPOINTS.OCR_VERIFY,
      method: 'POST',
      showError: false,
      data: {
        ocrLogId,
        accepted,
        systolic: accepted ? undefined : sysVal,
        diastolic: accepted ? undefined : diaVal,
        heartRate: accepted ? undefined : hrVal ?? undefined,
      },
    }).catch(() => {
      // Silent best-effort verification
    });
  },

  async saveRecord() {
    if (this.data.isSaving) return;
    if (!(await this.ensureConsentForAction('保存血压记录'))) return;

    const sysStr = this.data.systolic.trim();
    const diaStr = this.data.diastolic.trim();
    const hrStr = this.data.heartRate.trim();

    if (!sysStr || !diaStr) {
      wx.showToast({ title: '请输入高压和低压', icon: 'none' });
      return;
    }

    const sysVal = Number(sysStr);
    const diaVal = Number(diaStr);
    const hrVal = hrStr ? Number(hrStr) : null;

    if (!Number.isFinite(sysVal) || sysVal < 60 || sysVal > 300) {
      wx.showToast({ title: '高压（收缩压）范围应为 60-300', icon: 'none' });
      return;
    }
    if (!Number.isFinite(diaVal) || diaVal < 30 || diaVal > 200) {
      wx.showToast({ title: '低压（舒张压）范围应为 30-200', icon: 'none' });
      return;
    }
    if (sysVal <= diaVal) {
      wx.showToast({ title: '高压应大于低压，可点击上方对调', icon: 'none' });
      return;
    }
    if (hrVal !== null && (!Number.isFinite(hrVal) || hrVal < 20 || hrVal > 300)) {
      wx.showToast({ title: '心率范围应为 20-300', icon: 'none' });
      return;
    }

    const measuredDate = parseSafeDate(`${this.data.date} ${this.data.time}:00`);
    const measuredAt = measuredDate.toISOString();
    const activeProfileId = this.data.activeProfile?.id || 0;

    const payload: Record<string, any> = {
      systolic: sysVal,
      diastolic: diaVal,
      heartRate: hrVal,
      measuredAt,
      tags: Object.keys(this.data.selectedTags),
      note: this.data.note.trim(),
      ocrLogId: this.data.ocrLogId || null,
      arm: this.data.arm || 'unknown',
      posture: 'sitting',
    };
    if (activeProfileId > 0) {
      payload.profileId = activeProfileId;
    }

    const wasEditing = this.data.editingId > 0;
    const idempotencyKey = generateIdempotencyKey('record');

    // Silently report OCR verification without blocking save
    if (this.data.ocrLogId) {
      this.submitOcrVerificationSilent(sysVal, diaVal, hrVal);
    }

    this.setData({ isSaving: true });
    try {
      let serverEval: ServerEvaluation | undefined;

      if (wasEditing) {
        await request({
          url: `${API_ENDPOINTS.RECORDS}/${this.data.editingId}`,
          method: 'PUT',
          data: payload,
        });
        wx.showToast({ title: '修改已保存', icon: 'success' });
        this.resetFormState();
        this.showFeedbackCard(sysVal, diaVal, hrVal, undefined, false);
      } else {
        const res = await request<{ id?: number; evaluation?: ServerEvaluation }>({
          url: API_ENDPOINTS.RECORDS,
          method: 'POST',
          idempotencyKey,
          data: payload,
          showError: false,
        });
        serverEval = res?.evaluation;
        this.resetFormState();
        this.showFeedbackCard(sysVal, diaVal, hrVal, serverEval, false);
      }
    } catch (error: any) {
      console.error('Save record failed:', error);
      if (!wasEditing && isQuotaError(error)) {
        showQuotaNotice(error?.message || error?.data?.error);
        return;
      }

      const statusCode = Number(error?.statusCode || 0);
      // Network error or server unreachable on new record -> save offline safely
      if (!wasEditing && (!statusCode || statusCode >= 500 || statusCode === 401)) {
        const count = enqueueOfflineRecord(payload, idempotencyKey);
        this.setData({ offlineQueueCount: count });
        wx.showToast({
          title: '当前无网，已暂存手机，联网自动上传',
          icon: 'none',
          duration: 2800,
        });
        this.resetFormState();
        this.showFeedbackCard(sysVal, diaVal, hrVal, undefined, true);
        return;
      }

      wx.showToast({
        title: error?.message || error?.data?.error || '保存失败，请重试',
        icon: 'none',
      });
    } finally {
      this.setData({ isSaving: false });
    }
  },

  showFeedbackCard(
    systolic: number,
    diastolic: number,
    heartRate: number | null,
    serverEval: ServerEvaluation | undefined,
    isOfflineQueued: boolean
  ) {
    const targets = getProfileTargets(this.data.activeProfile);
    const localEval = evaluateBP(systolic, diastolic, targets);

    const feedbackData: FeedbackCardData = {
      systolic,
      diastolic,
      heartRate,
      levelText: serverEval?.label || localEval.text,
      color: serverEval?.color || localEval.color,
      bgColor: localEval.bgColor,
      advice: serverEval?.advice || localEval.detail,
      pulsePressure: serverEval?.pulse_pressure ?? localEval.pulsePressure,
      highPulsePressure: serverEval?.high_pulse_pressure ?? localEval.highPulsePressure,
      isCritical: serverEval?.is_critical ?? localEval.isCritical,
      isHypotension: serverEval?.is_hypotension ?? localEval.isHypotension,
      isOfflineQueued,
      emergencyPhone: this.data.activeProfile?.emergency_phone || '',
    };

    clearRetestTimer();
    this.setData({
      feedbackVisible: true,
      feedbackData,
      retestSeconds: 0,
      retestRunning: false,
      retestDisplay: '05:00',
    });
  },

  closeFeedbackModal() {
    clearRetestTimer();
    this.setData({
      feedbackVisible: false,
      retestRunning: false,
      retestSeconds: 0,
      retestDisplay: '05:00',
    });
  },

  startRetestCountdown() {
    if (this.data.retestRunning) {
      clearRetestTimer();
      this.setData({ retestRunning: false });
      return;
    }

    const startSeconds = this.data.retestSeconds > 0 ? this.data.retestSeconds : 300;
    this.setData({
      retestSeconds: startSeconds,
      retestRunning: true,
      retestDisplay: formatCountdown(startSeconds),
    });

    clearRetestTimer();
    retestTimer = setInterval(() => {
      const next = this.data.retestSeconds - 1;
      if (next <= 0) {
        clearRetestTimer();
        this.setData({
          retestSeconds: 0,
          retestRunning: false,
          retestDisplay: '00:00',
        });
        wx.vibrateLong({ fail: () => {} });
        wx.showModal({
          title: '5分钟静坐完成',
          content: '可以开始复测血压并记录本次数值了。',
          showCancel: false,
          confirmText: '去复测',
          success: () => {
            this.closeFeedbackModal();
          },
        });
        return;
      }
      this.setData({
        retestSeconds: next,
        retestDisplay: formatCountdown(next),
      });
    }, 1000) as unknown as number;
  },

  callEmergencyContact() {
    const phone = this.data.feedbackData?.emergencyPhone || this.data.activeProfile?.emergency_phone || '';
    if (!phone) {
      wx.showModal({
        title: '尚未设置紧急联系人',
        content: '可在「家庭成员」档案中设置紧急联系人电话，危急情况一键拨打。是否前往设置？',
        confirmText: '去设置',
        success: (res) => {
          if (res.confirm) {
            this.closeFeedbackModal();
            wx.navigateTo({ url: '/pages/family/index' });
          }
        },
      });
      return;
    }
    wx.makePhoneCall({ phoneNumber: phone, fail: () => {} });
  },

  call120() {
    wx.showModal({
      title: '拨打 120 急救电话',
      content: '如出现剧烈头痛、胸痛、呼吸困难、肢体麻木或意识模糊，请立即拨打 120。确认拨打？',
      confirmColor: '#cf1322',
      confirmText: '立即拨打',
      success: (res) => {
        if (res.confirm) {
          wx.makePhoneCall({ phoneNumber: '120', fail: () => {} });
        }
      },
    });
  },

  // Gentle subscribe quota replenishment during user-initiated medication check-in
  tryGentleReplenishSubscribe() {
    const tmplId = this.data.subscribeTemplateId;
    if (!tmplId || !this.data.medRemindersEnabled || this.data.subscribeQuota >= 5) {
      return;
    }
    wx.requestSubscribeMessage({
      tmplIds: [tmplId],
      success: (res) => {
        if (res[tmplId] === 'accept') {
          request<{ subscribe_quota?: number }>({
            url: API_ENDPOINTS.REMINDER_SUBSCRIBE_GRANT,
            method: 'POST',
            data: { count: 1 },
            showError: false,
          })
            .then((grantRes) => {
              if (typeof grantRes?.subscribe_quota === 'number') {
                this.setData({ subscribeQuota: grantRes.subscribe_quota });
              }
            })
            .catch(() => {});
        }
      },
      fail: () => {
        // Never interrupt check-in flow
      },
    });
  },

  async onMedCheckin(e: WechatMiniprogram.TouchEvent) {
    if (!this.data.canWrite) return;
    const medId = Number(e.currentTarget.dataset.medId);
    const slot = String(e.currentTarget.dataset.slot || '');
    const skipped = Boolean(e.currentTarget.dataset.skipped);
    if (!medId) return;

    if (!hasPrivacyConsent()) {
      const agreed = await this.ensureConsentForAction('记录服药打卡');
      if (!agreed) return;
    } else if (!skipped) {
      // Must be called synchronously in tap handler before awaiting network
      this.tryGentleReplenishSubscribe();
    }

    try {
      await request({
        url: API_ENDPOINTS.MEDICATION_LOG,
        method: 'POST',
        showError: false,
        data: {
          medicationId: medId,
          skipped,
          plannedDate: formatDateKey(new Date()),
          plannedSlot: slot,
          note: skipped ? '今日工作台标记跳过' : '今日工作台已服药',
        },
      });
      wx.showToast({ title: skipped ? '已标记跳过' : '已服药打卡', icon: 'success' });
      this.loadTodayMedications(this.data.activeProfile?.id || 0);
    } catch (error: any) {
      if (error?.statusCode === 409 || error?.data?.already_taken) {
        wx.showModal({
          title: '请勿重复服药',
          content: '该时段已经记录服药，请核对药盒，避免重复服用降压药。',
          showCancel: false,
          confirmText: '我知道了',
        });
        this.loadTodayMedications(this.data.activeProfile?.id || 0);
        return;
      }
      wx.showToast({
        title: error?.message || error?.data?.error || '打卡失败，请重试',
        icon: 'none',
      });
    }
  },

  onTakenSlotTap() {
    wx.showToast({
      title: '该时段已服药，请勿重复服用',
      icon: 'none',
      duration: 2400,
    });
  },

  async onMedUndo(e: WechatMiniprogram.TouchEvent) {
    if (!this.data.canWrite) return;
    if (!(await this.ensureConsentForAction('管理服药记录'))) return;
    const logId = Number(e.currentTarget.dataset.logId);
    if (!logId) return;

    wx.showModal({
      title: '撤回打卡',
      content: '确认撤回这条服药记录吗？撤回后可重新打卡。',
      confirmText: '确认撤回',
      success: async (res) => {
        if (!res.confirm) return;
        try {
          await request({
            url: `${API_ENDPOINTS.MEDICATION_LOG}/${logId}`,
            method: 'DELETE',
          });
          wx.showToast({ title: '已撤回', icon: 'success' });
          this.loadTodayMedications(this.data.activeProfile?.id || 0);
        } catch (error) {
          console.error('Undo medication log failed', error);
        }
      },
    });
  },
});
