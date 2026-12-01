import { API_ENDPOINTS } from '../../config';
import { formatDateKey, formatTimeHM } from '../../utils/bp';
import { hasPrivacyConsent, requestPrivacyConsent } from '../../utils/privacy';
import { ensureLogin, request } from '../../utils/request';
import {
  fetchAndSyncProfiles,
  getActiveProfile,
  isElderMode,
  ProfileItem,
} from '../../utils/theme';

interface DrugPreset {
  name: string;
  brand: string;
  label: string;
}

interface MedicationGroup {
  category: string;
  items: DrugPreset[];
}

const COMMON_HYPERTENSION_MEDICATION_GROUPS: MedicationGroup[] = [
  {
    category: 'CCB（地平类）',
    items: [
      { name: '氨氯地平', brand: '络活喜', label: '氨氯地平（络活喜）' },
      { name: '硝苯地平控释片', brand: '拜新同', label: '硝苯地平控释片（拜新同）' },
      { name: '左旋氨氯地平', brand: '施慧达', label: '左旋氨氯地平（施慧达）' },
      { name: '非洛地平', brand: '波依定', label: '非洛地平（波依定）' },
      { name: '乐卡地平', brand: '再宁平', label: '乐卡地平（再宁平）' },
    ],
  },
  {
    category: 'ARB（沙坦类）',
    items: [
      { name: '缬沙坦', brand: '代文', label: '缬沙坦（代文）' },
      { name: '厄贝沙坦', brand: '安博维', label: '厄贝沙坦（安博维）' },
      { name: '氯沙坦', brand: '科素亚', label: '氯沙坦（科素亚）' },
      { name: '替米沙坦', brand: '美卡素', label: '替米沙坦（美卡素）' },
      { name: '奥美沙坦', brand: '傲坦', label: '奥美沙坦（傲坦）' },
      { name: '阿利沙坦酯', brand: '信立坦', label: '阿利沙坦酯（信立坦）' },
    ],
  },
  {
    category: '复方制剂',
    items: [
      { name: '沙库巴曲缬沙坦', brand: '诺欣妥', label: '沙库巴曲缬沙坦（诺欣妥）' },
      { name: '缬沙坦氨氯地平', brand: '倍博特', label: '缬沙坦氨氯地平（倍博特）' },
      { name: '厄贝沙坦氢氯噻嗪', brand: '安博诺', label: '厄贝沙坦氢氯噻嗪（安博诺）' },
      { name: '氨氯地平贝那普利', brand: '', label: '氨氯地平贝那普利' },
      { name: '替米沙坦氨氯地平', brand: '', label: '替米沙坦氨氯地平' },
    ],
  },
  {
    category: 'β 受体阻滞剂（洛尔类）',
    items: [
      { name: '美托洛尔', brand: '倍他乐克', label: '美托洛尔（倍他乐克）' },
      { name: '比索洛尔', brand: '康忻', label: '比索洛尔（康忻）' },
      { name: '卡维地洛', brand: '达利全', label: '卡维地洛（达利全）' },
    ],
  },
  {
    category: 'ACEI（普利类）',
    items: [
      { name: '培哚普利', brand: '雅施达', label: '培哚普利（雅施达）' },
      { name: '贝那普利', brand: '洛汀新', label: '贝那普利（洛汀新）' },
      { name: '依那普利', brand: '悦宁定', label: '依那普利（悦宁定）' },
      { name: '福辛普利', brand: '蒙诺', label: '福辛普利（蒙诺）' },
    ],
  },
  {
    category: '利尿剂',
    items: [
      { name: '吲达帕胺', brand: '纳催离', label: '吲达帕胺（纳催离）' },
      { name: '氢氯噻嗪', brand: '', label: '氢氯噻嗪' },
      { name: '螺内酯', brand: '', label: '螺内酯' },
    ],
  },
];

const COMMON_DOSAGE_OPTIONS = [
  '2.5mg',
  '5mg',
  '10mg',
  '20mg',
  '30mg',
  '40mg',
  '50mg',
  '80mg',
  '100mg',
  '150mg',
  '半片',
  '1片',
];

const COMMON_FREQUENCY_OPTIONS = [
  '每日1次',
  '每日2次',
  '每日早晨1次',
  '每日早晚各1次',
  '睡前1次',
  '遵医嘱',
];

interface TodaySlotAPI {
  slot: string;
  status: 'pending' | 'taken' | 'skipped';
  log_id?: number;
  action_at?: string;
}

interface TodaySlotView {
  slot: string;
  status: 'pending' | 'taken' | 'skipped';
  logId: number;
  actionTimeText: string;
}

interface MedicationAPIItem {
  id: number;
  name: string;
  brand_name?: string;
  dosage: string;
  frequency: string;
  reminder_time: string;
  schedule_times?: string[];
  is_active: boolean;
  created_at: string;
  today_slots?: TodaySlotAPI[];
}

interface MedicationViewItem extends MedicationAPIItem {
  brandName: string;
  scheduleTimes: string[];
  scheduleText: string;
  todaySlots: TodaySlotView[];
  adherenceRateText: string;
  takenCount: number;
  expectedCount: number;
  skippedCount: number;
}

interface AdherenceItem {
  medication_id: number;
  name: string;
  expected_count?: number;
  taken_count: number;
  skipped_count: number;
  total_logs?: number;
  adherence_rate: number;
}

function normalizeSlots(times?: string[], fallback?: string): string[] {
  const raw = Array.isArray(times) && times.length > 0 ? times : [fallback || '08:00'];
  const unique = Array.from(new Set(raw.map((t) => String(t || '').trim()).filter(Boolean)));
  unique.sort((a, b) => a.localeCompare(b));
  return unique.length > 0 ? unique : ['08:00'];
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
    activeProfile: null as ProfileItem | null,
    activeProfileName: '本人',
    canWrite: true,

    isLoading: false,
    loadError: '',
    formVisible: false,
    editingId: 0,

    // Form fields
    name: '',
    brandName: '',
    dosage: '',
    frequency: '每日1次',
    scheduleTimes: ['08:00'] as string[],
    medicationGroups: COMMON_HYPERTENSION_MEDICATION_GROUPS,
    dosageOptions: COMMON_DOSAGE_OPTIONS,
    frequencyOptions: COMMON_FREQUENCY_OPTIONS,

    // List & adherence
    medications: [] as MedicationViewItem[],
    activeMedCount: 0,
    averageAdherence: 0,

    // Reminder preferences + honest quota tracking
    medRemindersEnabled: false,
    measureRemindersEnabled: false,
    measureReminderTime: '08:00',
    subscribeTemplateId: '',
    subscribeQuota: 0,
    grantingQuota: false,
  },

  onShow() {
    const consented = hasPrivacyConsent();
    this.setData({
      elderMode: isElderMode(),
      privacyConsented: consented,
    });
    if (!consented) {
      return;
    }
    const cached = getActiveProfile();
    if (cached) {
      this.setData({
        activeProfile: cached,
        activeProfileName: cached.display_name || '本人',
        canWrite: cached.role !== 'viewer',
      });
    }
    this.initAndLoad();
  },

  async onRequestConsent() {
    const agreed = await requestPrivacyConsent('管理用药方案与服药打卡');
    if (agreed) {
      await this.onPrivacyAgreed();
    }
  },

  async onPrivacyAgreed() {
    this.setData({ privacyConsented: true });
    if (!wx.getStorageSync('token')) {
      await ensureLogin();
    }
    this.initAndLoad();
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

  async initAndLoad() {
    if (!hasPrivacyConsent()) return;
    if (!wx.getStorageSync('token')) {
      await ensureLogin();
    }
    try {
      const { activeProfile } = await fetchAndSyncProfiles();
      if (activeProfile) {
        this.setData({
          activeProfile,
          activeProfileName: activeProfile.display_name || '本人',
          canWrite: activeProfile.role !== 'viewer',
        });
      }
    } catch {
      // use cached profile
    }
    await Promise.all([this.loadData(), this.loadReminderPrefs()]);
  },

  async loadReminderPrefs() {
    try {
      const res: any = await request({
        url: API_ENDPOINTS.REMINDER_PREFS,
        method: 'GET',
        showError: false,
      });
      this.setData({
        medRemindersEnabled: !!res?.med_reminders_enabled,
        measureRemindersEnabled: !!res?.measure_reminders_enabled,
        measureReminderTime: res?.measure_reminder_time || '08:00',
        subscribeTemplateId: res?.template_id || '',
        subscribeQuota: Number(res?.subscribe_quota || 0),
      });
    } catch {
      // ignore
    }
  },

  requestSubscribeAuth(): Promise<boolean> {
    const templateId = this.data.subscribeTemplateId;
    if (!templateId) {
      wx.showToast({ title: '暂未配置微信提醒模板', icon: 'none' });
      return Promise.resolve(false);
    }
    return new Promise((resolve) => {
      wx.requestSubscribeMessage({
        tmplIds: [templateId],
        success: (res) => {
          const accepted = res[templateId] === 'accept';
          if (!accepted) {
            wx.showToast({ title: '未同意订阅，本次未增加额度', icon: 'none' });
          }
          resolve(accepted);
        },
        fail: () => {
          wx.showToast({ title: '调起微信订阅失败，请稍后重试', icon: 'none' });
          resolve(false);
        },
      });
    });
  },

  async grantQuotaOnServer(count = 1) {
    try {
      const res = await request<{ subscribe_quota?: number }>({
        url: API_ENDPOINTS.REMINDER_SUBSCRIBE_GRANT,
        method: 'POST',
        data: { count },
        showError: false,
      });
      if (typeof res?.subscribe_quota === 'number') {
        this.setData({ subscribeQuota: res.subscribe_quota });
      } else {
        this.setData({ subscribeQuota: this.data.subscribeQuota + count });
      }
    } catch (err) {
      console.error('Failed to grant subscribe quota', err);
    }
  },

  async onGrantSubscribeQuota() {
    if (!hasPrivacyConsent()) {
      await this.ensureConsent('订阅微信服药与测量提醒');
      return;
    }
    if (this.data.grantingQuota) return;
    this.setData({ grantingQuota: true });
    try {
      const accepted = await this.requestSubscribeAuth();
      if (accepted) {
        await this.grantQuotaOnServer(1);
        wx.showToast({ title: '提醒次数 +1', icon: 'success' });
      }
    } finally {
      this.setData({ grantingQuota: false });
    }
  },

  async saveReminderPrefs(partial: Record<string, any>) {
    try {
      const res: any = await request({
        url: API_ENDPOINTS.REMINDER_PREFS,
        method: 'PUT',
        data: partial,
      });
      this.setData({
        medRemindersEnabled: !!res?.med_reminders_enabled,
        measureRemindersEnabled: !!res?.measure_reminders_enabled,
        measureReminderTime: res?.measure_reminder_time || '08:00',
        subscribeTemplateId: res?.template_id || this.data.subscribeTemplateId,
        subscribeQuota:
          typeof res?.subscribe_quota === 'number'
            ? res.subscribe_quota
            : this.data.subscribeQuota,
      });
    } catch (error) {
      console.error('Failed to save reminder prefs', error);
    }
  },

  async onMedReminderSwitch(e: WechatMiniprogram.SwitchChange) {
    const enabled = !!e.detail.value;
    if (!hasPrivacyConsent()) {
      this.setData({ medRemindersEnabled: false });
      await this.ensureConsent('开启用药时间提醒');
      return;
    }
    if (enabled && this.data.subscribeTemplateId) {
      const ok = await this.requestSubscribeAuth();
      if (ok) {
        await this.grantQuotaOnServer(1);
      } else if (this.data.subscribeQuota <= 0) {
        this.setData({ medRemindersEnabled: false });
        return;
      }
    }
    this.setData({ medRemindersEnabled: enabled });
    await this.saveReminderPrefs({ med_reminders_enabled: enabled });
  },

  async onMeasureReminderSwitch(e: WechatMiniprogram.SwitchChange) {
    const enabled = !!e.detail.value;
    if (!hasPrivacyConsent()) {
      this.setData({ measureRemindersEnabled: false });
      await this.ensureConsent('开启每日测血压提醒');
      return;
    }
    if (enabled && this.data.subscribeTemplateId) {
      const ok = await this.requestSubscribeAuth();
      if (ok) {
        await this.grantQuotaOnServer(1);
      } else if (this.data.subscribeQuota <= 0) {
        this.setData({ measureRemindersEnabled: false });
        return;
      }
    }
    this.setData({ measureRemindersEnabled: enabled });
    await this.saveReminderPrefs({ measure_reminders_enabled: enabled });
  },

  async onMeasureReminderTimeChange(e: WechatMiniprogram.PickerChange) {
    const measureReminderTime = e.detail.value as string;
    this.setData({ measureReminderTime });
    await this.saveReminderPrefs({ measure_reminder_time: measureReminderTime });
  },

  async loadData() {
    this.setData({ isLoading: true, loadError: '' });
    const profileId = this.data.activeProfile?.id || 0;
    const profileQuery = profileId > 0 ? `?profile_id=${profileId}` : '';
    const adherenceQuery = profileId > 0 ? `?days=30&profile_id=${profileId}` : '?days=30';

    try {
      const [medRes, adherenceRes] = await Promise.all([
        request<{ data?: MedicationAPIItem[] }>({
          url: `${API_ENDPOINTS.MEDICATIONS}${profileQuery}`,
          method: 'GET',
          showError: false,
        }),
        request<{ data?: AdherenceItem[] }>({
          url: `${API_ENDPOINTS.MEDICATION_ADHERENCE}${adherenceQuery}`,
          method: 'GET',
          showError: false,
        }),
      ]);

      const adherence = adherenceRes?.data || [];
      const adherenceByMed = new Map(adherence.map((a) => [a.medication_id, a]));
      const rawMeds = medRes?.data || [];

      const medications: MedicationViewItem[] = rawMeds.map((item) => {
        const adh = adherenceByMed.get(item.id);
        const scheduleTimes = normalizeSlots(item.schedule_times, item.reminder_time);
        const rawSlots: TodaySlotAPI[] =
          Array.isArray(item.today_slots) && item.today_slots.length > 0
            ? item.today_slots
            : scheduleTimes.map((s) => ({ slot: s, status: 'pending' as const }));

        const todaySlots: TodaySlotView[] = rawSlots.map((st) => ({
          slot: st.slot || '08:00',
          status: st.status || 'pending',
          logId: Number(st.log_id || 0),
          actionTimeText: formatActionTime(st.action_at),
        }));

        const expectedCount = adh?.expected_count ?? 0;
        const takenCount = adh?.taken_count ?? 0;
        const skippedCount = adh?.skipped_count ?? 0;
        const rate = adh ? Math.round(adh.adherence_rate) : 0;

        return {
          ...item,
          brandName: item.brand_name || '',
          scheduleTimes,
          scheduleText: scheduleTimes.join('、'),
          todaySlots,
          adherenceRateText: adh ? `${rate}%` : '暂无',
          takenCount,
          expectedCount,
          skippedCount,
        };
      });

      const activeMeds = medications.filter((m) => m.is_active);
      const validAdh = adherence.filter((a) => (a.expected_count ?? a.total_logs ?? 0) > 0);
      const averageAdherence =
        validAdh.length > 0
          ? Math.round(
              validAdh.reduce((sum, item) => sum + Number(item.adherence_rate || 0), 0) /
                validAdh.length
            )
          : 0;

      this.setData({
        medications,
        activeMedCount: activeMeds.length,
        averageAdherence,
        loadError: '',
      });
    } catch (error) {
      console.error('Failed to load medications', error);
      this.setData({ loadError: '用药数据加载失败，点此重试' });
    } finally {
      this.setData({ isLoading: false });
    }
  },

  async showCreateForm() {
    if (!this.data.canWrite) return;
    if (!(await this.ensureConsent('添加常用降压药'))) return;
    this.setData({
      formVisible: true,
      editingId: 0,
      name: '',
      brandName: '',
      dosage: '',
      frequency: '每日1次',
      scheduleTimes: ['08:00'],
    });
  },

  hideForm() {
    this.setData({ formVisible: false, editingId: 0 });
  },

  editMedication(e: WechatMiniprogram.TouchEvent) {
    if (!this.data.canWrite) return;
    const item = e.currentTarget.dataset.item as MedicationViewItem;
    if (!item) return;

    this.setData({
      formVisible: true,
      editingId: item.id,
      name: item.name,
      brandName: item.brandName || item.brand_name || '',
      dosage: item.dosage || '',
      frequency: item.frequency || '',
      scheduleTimes: normalizeSlots(item.scheduleTimes, item.reminder_time),
    });
  },

  selectMedication(e: WechatMiniprogram.TouchEvent) {
    const name = String(e.currentTarget.dataset.name || '');
    const brand = String(e.currentTarget.dataset.brand || '');
    if (!name) return;
    this.setData({ name, brandName: brand });
  },

  onNameInput(e: WechatMiniprogram.Input) {
    this.setData({ name: e.detail.value });
  },

  onBrandNameInput(e: WechatMiniprogram.Input) {
    this.setData({ brandName: e.detail.value });
  },

  onDosageInput(e: WechatMiniprogram.Input) {
    this.setData({ dosage: e.detail.value });
  },

  selectDosageOption(e: WechatMiniprogram.TouchEvent) {
    const dosage = String(e.currentTarget.dataset.value || '');
    if (!dosage) return;
    this.setData({ dosage });
  },

  onFrequencyInput(e: WechatMiniprogram.Input) {
    this.setData({ frequency: e.detail.value });
  },

  selectFrequencyOption(e: WechatMiniprogram.TouchEvent) {
    const frequency = String(e.currentTarget.dataset.value || '');
    if (!frequency) return;
    let nextSlots = this.data.scheduleTimes;
    if ((frequency === '每日2次' || frequency === '每日早晚各1次') && nextSlots.length === 1) {
      nextSlots = ['08:00', '20:00'];
    } else if (frequency === '睡前1次' && nextSlots.length === 1 && nextSlots[0] === '08:00') {
      nextSlots = ['21:30'];
    }
    this.setData({ frequency, scheduleTimes: nextSlots });
  },

  applySlotPreset(e: WechatMiniprogram.TouchEvent) {
    const preset = String(e.currentTarget.dataset.preset || '');
    if (preset === 'morning') {
      this.setData({ scheduleTimes: ['08:00'] });
    } else if (preset === 'twice') {
      this.setData({ scheduleTimes: ['08:00', '20:00'] });
    } else if (preset === 'thrice') {
      this.setData({ scheduleTimes: ['08:00', '12:30', '20:00'] });
    } else if (preset === 'bedtime') {
      this.setData({ scheduleTimes: ['21:30'] });
    }
  },

  onSlotTimeChange(e: WechatMiniprogram.PickerChange) {
    const index = Number(e.currentTarget.dataset.index);
    const value = String(e.detail.value || '08:00');
    const next = [...this.data.scheduleTimes];
    if (index >= 0 && index < next.length) {
      next[index] = value;
      this.setData({ scheduleTimes: next });
    }
  },

  addScheduleSlot() {
    if (this.data.scheduleTimes.length >= 6) {
      wx.showToast({ title: '最多设置 6 个服药时段', icon: 'none' });
      return;
    }
    const candidates = ['08:00', '20:00', '12:30', '18:00', '21:30', '07:00'];
    const unused = candidates.find((c) => !this.data.scheduleTimes.includes(c)) || '12:00';
    this.setData({
      scheduleTimes: [...this.data.scheduleTimes, unused],
    });
  },

  removeScheduleSlot(e: WechatMiniprogram.TouchEvent) {
    const index = Number(e.currentTarget.dataset.index);
    if (this.data.scheduleTimes.length <= 1) {
      wx.showToast({ title: '至少保留一个服药时间', icon: 'none' });
      return;
    }
    const next = this.data.scheduleTimes.filter((_, idx) => idx !== index);
    this.setData({ scheduleTimes: next });
  },

  async saveMedication() {
    if (!this.data.canWrite) return;
    if (!(await this.ensureConsent('保存药物信息'))) return;
    if (!this.data.name.trim()) {
      wx.showToast({ title: '请输入药物名称', icon: 'none' });
      return;
    }

    const scheduleTimes = normalizeSlots(this.data.scheduleTimes, '08:00');
    const profileId = this.data.activeProfile?.id || 0;

    const payload: Record<string, any> = {
      name: this.data.name.trim(),
      brandName: this.data.brandName.trim(),
      dosage: this.data.dosage.trim(),
      frequency: this.data.frequency.trim(),
      reminderTime: scheduleTimes[0],
      scheduleTimes,
    };
    if (profileId > 0) {
      payload.profileId = profileId;
    }

    try {
      if (this.data.editingId) {
        await request({
          url: `${API_ENDPOINTS.MEDICATIONS}/${this.data.editingId}`,
          method: 'PUT',
          data: payload,
        });
      } else {
        await request({
          url: API_ENDPOINTS.MEDICATIONS,
          method: 'POST',
          data: payload,
        });
      }

      wx.showToast({ title: this.data.editingId ? '已更新' : '已添加', icon: 'success' });
      this.hideForm();
      this.loadData();
    } catch (error) {
      console.error('Failed to save medication', error);
    }
  },

  async logSlotMedication(e: WechatMiniprogram.TouchEvent) {
    if (!this.data.canWrite) return;
    if (!(await this.ensureConsent('记录服药打卡'))) return;
    const medicationId = Number(e.currentTarget.dataset.id);
    const slot = String(e.currentTarget.dataset.slot || '');
    const skipped = Boolean(e.currentTarget.dataset.skipped);
    if (!medicationId) return;

    try {
      await request({
        url: API_ENDPOINTS.MEDICATION_LOG,
        method: 'POST',
        showError: false,
        data: {
          medicationId,
          skipped,
          plannedDate: formatDateKey(new Date()),
          plannedSlot: slot,
          note: skipped ? '用户标记跳过' : '用户手动打卡',
        },
      });
      wx.showToast({ title: skipped ? '已记录跳过' : '服药已打卡', icon: 'success' });
      this.loadData();
    } catch (error: any) {
      if (error?.statusCode === 409 || error?.data?.already_taken) {
        wx.showModal({
          title: '请勿重复服药',
          content: '该时段已经服药打卡，请核对药盒避免重复服用。',
          showCancel: false,
          confirmText: '我知道了',
        });
        this.loadData();
        return;
      }
      wx.showToast({
        title: error?.message || error?.data?.error || '打卡失败，请重试',
        icon: 'none',
      });
    }
  },

  onTakenBadgeTap() {
    wx.showToast({
      title: '该时段已服药，请勿重复服用',
      icon: 'none',
      duration: 2400,
    });
  },

  async undoMedicationLog(e: WechatMiniprogram.TouchEvent) {
    if (!this.data.canWrite) return;
    if (!(await this.ensureConsent('撤回服药打卡'))) return;
    const logId = Number(e.currentTarget.dataset.logId);
    if (!logId) return;

    wx.showModal({
      title: '撤回服药打卡',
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
          this.loadData();
        } catch (error) {
          console.error('Failed to undo medication log', error);
        }
      },
    });
  },

  async stopMedication(e: WechatMiniprogram.TouchEvent) {
    if (!this.data.canWrite) return;
    if (!(await this.ensureConsent('停用药物'))) return;
    const medicationId = Number(e.currentTarget.dataset.id);
    if (!medicationId) return;

    wx.showModal({
      title: '停用药物',
      content: '停用后不会删除历史服药记录，确认停用吗？',
      confirmColor: '#cf1322',
      success: async (res) => {
        if (!res.confirm) return;
        try {
          await request({
            url: `${API_ENDPOINTS.MEDICATIONS}/${medicationId}`,
            method: 'DELETE',
          });
          wx.showToast({ title: '已停用', icon: 'success' });
          this.loadData();
        } catch (error) {
          console.error('Failed to stop medication', error);
        }
      },
    });
  },
});
