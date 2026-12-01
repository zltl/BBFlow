import { API_ENDPOINTS } from '../../config';
import {
  evaluateBP,
  formatDateTime,
  parseSafeDate,
} from '../../utils/bp';
import {
  hasPrivacyConsent,
  openPrivacyPolicy,
  openUserAgreement,
  requestPrivacyConsent,
} from '../../utils/privacy';
import { ensureLogin, request } from '../../utils/request';
import { parseShareInput } from '../../utils/share';
import {
  fetchAndSyncProfiles,
  getActiveProfileId,
  getProfileTargets,
  isElderMode,
  ProfileItem,
  setActiveProfile,
} from '../../utils/theme';

interface EnrichedProfile extends ProfileItem {
  relationLabel: string;
  roleLabel: string;
  sourceLabel: string;
  isActive: boolean;
  latestBpText: string;
  latestBpTime: string;
  latestBpColor: string;
  latestBpBg: string;
  latestBpStatus: string;
  medProgressText: string;
  ageText: string;
}

interface CaregiverItem {
  binding_id: number;
  caregiver_openid: string;
  nickname: string;
  avatar_url: string;
  role: 'viewer' | 'manager';
  roleLabel: string;
  sourceLabel: string;
  createdAtText: string;
}

interface ProfileFormState {
  id: number;
  display_name: string;
  relation: string;
  birth_year: string;
  conditions: string[];
  target_sys_high: string;
  target_dia_high: string;
  target_sys_low: string;
  target_dia_low: string;
  emergency_phone: string;
  is_default: boolean;
}

const RELATION_PRESETS = ['本人', '配偶', '子女', '爸爸', '妈妈', '亲友'];

const LEGACY_RELATION_LABELS: Record<string, string> = {
  self: '本人',
  father: '爸爸',
  mother: '妈妈',
  spouse: '配偶',
  partner: '伴侣',
  child: '子女',
  elder: '长辈',
  family: '家人',
  other: '其他家人',
};

const CONDITION_OPTIONS = ['糖尿病', '慢性肾病', '冠心病'];

const TARGET_PRESETS = [
  { key: 'under65', label: '<65岁 135/85', sysHigh: 135, diaHigh: 85, sysLow: 90, diaLow: 60 },
  { key: '65to79', label: '65-79岁 140/90', sysHigh: 140, diaHigh: 90, sysLow: 90, diaLow: 60 },
  { key: 'over80', label: '≥80岁 150/90', sysHigh: 150, diaHigh: 90, sysLow: 90, diaLow: 60 },
  { key: 'chronic', label: '合并慢病 130/80', sysHigh: 130, diaHigh: 80, sysLow: 90, diaLow: 60 },
];

function getRelationLabel(relation: string): string {
  const trimmed = String(relation || '').trim();
  if (!trimmed) return '';
  return LEGACY_RELATION_LABELS[trimmed] || trimmed;
}

function createEmptyForm(): ProfileFormState {
  return {
    id: 0,
    display_name: '',
    relation: '',
    birth_year: '',
    conditions: [],
    target_sys_high: '135',
    target_dia_high: '85',
    target_sys_low: '90',
    target_dia_low: '60',
    emergency_phone: '',
    is_default: false,
  };
}

Page({
  data: {
    elderMode: false,
    privacyConsented: false,
    isLoading: false,
    loadError: '',
    activeProfileId: 0,
    ownProfiles: [] as EnrichedProfile[],
    caredProfiles: [] as EnrichedProfile[],

    // Add / Edit Profile Modal
    showProfileModal: false,
    isEditing: false,
    isSavingProfile: false,
    form: createEmptyForm(),
    relationPresets: RELATION_PRESETS,
    conditionOptions: CONDITION_OPTIONS,
    targetPresets: TARGET_PRESETS,
    conditionSelectedMap: {} as Record<string, boolean>,

    // Remote caregiving - invite panel
    inviteProfileId: 0,
    inviteProfileName: '',
    inviteRole: 'viewer' as 'viewer' | 'manager',
    generatedCode: '',
    generatedCodeChars: [] as string[],
    generatedExpiresText: '',
    isGeneratingCode: false,
    caregivers: [] as CaregiverItem[],
    loadingCaregivers: false,

    // Remote caregiving - import / bind panel (caregiver side)
    importInput: '',
    importRemark: '',
    previewText: '',
    previewError: '',
    isPreviewing: false,
    isImporting: false,
  },

  _rawOwnProfiles: [] as ProfileItem[],
  _rawCaredProfiles: [] as ProfileItem[],
  _pendingCareCode: '',
  _pendingAction: '',
  _previewTimer: null as number | null,
  _lastPreviewToken: '',

  onLoad(options: Record<string, string | undefined>) {
    const elderMode = isElderMode();
    this.setData({ elderMode });

    if (options?.action === 'import') {
      this._pendingAction = 'import';
    }

    const queryCode = String(options?.careCode || '').trim();
    const storedCode = String(wx.getStorageSync('pending_care_code') || '').trim();
    const incomingCode = queryCode || storedCode;
    if (storedCode) {
      wx.removeStorageSync('pending_care_code');
    }

    if (incomingCode && /^\d{6}$/.test(incomingCode)) {
      this._pendingCareCode = incomingCode;
      this.setData({ importInput: incomingCode });
    }
  },

  async onShow() {
    const consented = hasPrivacyConsent();
    this.setData({
      elderMode: isElderMode(),
      privacyConsented: consented,
    });
    const storedCode = String(wx.getStorageSync('pending_care_code') || '').trim();
    if (storedCode) {
      wx.removeStorageSync('pending_care_code');
      if (/^\d{6}$/.test(storedCode) && !this._pendingCareCode) {
        this._pendingCareCode = storedCode;
        this.setData({ importInput: storedCode });
      }
    }

    if (!consented) {
      return;
    }

    if (!wx.getStorageSync('token')) {
      await ensureLogin();
    }
    await this.loadProfiles();

    if (this._pendingCareCode) {
      const code = this._pendingCareCode;
      this._pendingCareCode = '';
      this.promptAutoBind(code);
    } else if (this._pendingAction === 'import') {
      this._pendingAction = '';
      wx.pageScrollTo({
        selector: '#care-bind-section',
        duration: 300,
      });
    }
  },

  openUserAgreement() {
    openUserAgreement();
  },

  openPrivacyPolicy() {
    openPrivacyPolicy();
  },

  async onRequestConsent() {
    const agreed = await requestPrivacyConsent('管理家庭成员档案与亲情守护');
    if (agreed) {
      await this.onPrivacyAgreed();
    }
  },

  async onPrivacyAgreed() {
    this.setData({ privacyConsented: true });
    if (!wx.getStorageSync('token')) {
      await ensureLogin();
    }
    await this.loadProfiles();
    if (this._pendingCareCode) {
      const code = this._pendingCareCode;
      this._pendingCareCode = '';
      this.promptAutoBind(code);
    } else if (this._pendingAction === 'import') {
      this._pendingAction = '';
      wx.pageScrollTo({
        selector: '#care-bind-section',
        duration: 300,
      });
    }
  },

  async ensureFamilyConsent(reason: string): Promise<boolean> {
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

  async onPullDownRefresh() {
    await this.loadProfiles();
    wx.stopPullDownRefresh();
  },

  enrichProfile(item: ProfileItem, activeId: number): EnrichedProfile {
    const targets = getProfileTargets(item);
    let latestBpText = '暂无记录';
    let latestBpTime = '';
    let latestBpColor = '#64748b';
    let latestBpBg = '#f1f5f9';
    let latestBpStatus = '';

    if (item.latest_bp && item.latest_bp.systolic > 0 && item.latest_bp.diastolic > 0) {
      const bp = item.latest_bp;
      const evalInfo = evaluateBP(bp.systolic, bp.diastolic, targets);
      const hrPart = bp.heart_rate && bp.heart_rate > 0 ? ` · 心率 ${bp.heart_rate}` : '';
      latestBpText = `${bp.systolic}/${bp.diastolic}${hrPart}`;
      latestBpTime = bp.measured_at ? formatDateTime(bp.measured_at) : '';
      latestBpColor = evalInfo.color;
      latestBpBg = evalInfo.bgColor;
      latestBpStatus = evalInfo.text;
    }

    const taken = Number(item.today_med_taken || 0);
    const total = Number(item.today_med_total || 0);
    const medProgressText = total > 0 ? `今日用药 ${taken}/${total}` : '暂未设置用药';

    const currentYear = new Date().getFullYear();
    const ageText =
      item.birth_year && item.birth_year > 1900 && item.birth_year <= currentYear
        ? `${currentYear - item.birth_year}岁`
        : '';

    const roleLabel =
      item.role === 'owner'
        ? '管理员'
        : item.role === 'manager'
          ? '可协助记录/管药'
          : '仅查看';

    const sourceLabel =
      item.role === 'owner'
        ? ''
        : item.source === 'share_link'
          ? '分享链接导入'
          : '亲情码绑定';

    return {
      ...item,
      conditions: Array.isArray(item.conditions) ? item.conditions : [],
      relationLabel: getRelationLabel(item.relation),
      roleLabel,
      sourceLabel,
      isActive: item.id === activeId,
      latestBpText,
      latestBpTime,
      latestBpColor,
      latestBpBg,
      latestBpStatus,
      medProgressText,
      ageText,
    };
  },

  async loadProfiles() {
    this.setData({ isLoading: true, loadError: '' });
    try {
      const { ownProfiles, caredProfiles, activeProfile } = await fetchAndSyncProfiles();
      this._rawOwnProfiles = ownProfiles;
      this._rawCaredProfiles = caredProfiles;

      const activeId = activeProfile ? activeProfile.id : getActiveProfileId();
      const enrichedOwn = ownProfiles.map((p) => this.enrichProfile(p, activeId));
      const enrichedCared = caredProfiles.map((p) => this.enrichProfile(p, activeId));

      let inviteProfileId = this.data.inviteProfileId;
      let inviteProfileName = this.data.inviteProfileName;
      const existingInvite = ownProfiles.find((p) => p.id === inviteProfileId);
      if (!existingInvite && ownProfiles.length > 0) {
        const preferred =
          ownProfiles.find((p) => p.id === activeId) ||
          ownProfiles.find((p) => p.is_default) ||
          ownProfiles[0];
        inviteProfileId = preferred.id;
        inviteProfileName = preferred.display_name;
      } else if (existingInvite) {
        inviteProfileName = existingInvite.display_name;
      }

      this.setData({
        activeProfileId: activeId,
        ownProfiles: enrichedOwn,
        caredProfiles: enrichedCared,
        inviteProfileId,
        inviteProfileName,
        loadError: '',
      });

      if (inviteProfileId > 0) {
        this.loadCaregivers(inviteProfileId);
      }
    } catch (err) {
      console.error('Failed to load profiles', err);
      this.setData({ loadError: '家庭档案加载失败，点此重试' });
    } finally {
      this.setData({ isLoading: false });
    }
  },

  async loadCaregivers(profileId: number) {
    if (!profileId) return;
    this.setData({ loadingCaregivers: true });
    try {
      const res = await request<any>({
        url: `${API_ENDPOINTS.PROFILES}/${profileId}/caregivers`,
        method: 'GET',
        showError: false,
      });
      const rawList = Array.isArray(res?.data)
        ? res.data
        : Array.isArray(res?.caregivers)
          ? res.caregivers
          : [];
      const caregivers: CaregiverItem[] = rawList.map((item: any) => {
        const role: 'viewer' | 'manager' = item.role === 'manager' ? 'manager' : 'viewer';
        const shareRemark = String(item.share_remark || '').trim();
        const sourceLabel =
          item.source === 'share_link'
            ? (shareRemark ? `分享链接（${shareRemark}）` : '分享链接导入')
            : '亲情码绑定';
        return {
          binding_id: Number(item.binding_id || item.id || 0),
          caregiver_openid: String(item.caregiver_openid || ''),
          nickname: String(item.nickname || '微信家人'),
          avatar_url: String(item.avatar_url || '/assets/default-avatar.png'),
          role,
          roleLabel: role === 'manager' ? '可协助记录/管药' : '仅查看',
          sourceLabel,
          createdAtText: item.created_at ? formatDateTime(item.created_at) : '',
        };
      });
      this.setData({ caregivers });
    } catch (err) {
      console.error('Failed to load caregivers', err);
      this.setData({ caregivers: [] });
    } finally {
      this.setData({ loadingCaregivers: false });
    }
  },

  switchToProfile(e: WechatMiniprogram.TouchEvent) {
    const id = Number(e.currentTarget.dataset.id);
    const all: ProfileItem[] = [...this._rawOwnProfiles, ...this._rawCaredProfiles];
    const target = all.find((p: ProfileItem) => p.id === id);
    if (!target) return;

    setActiveProfile(target);
    this.setData({
      activeProfileId: target.id,
      ownProfiles: this._rawOwnProfiles.map((p: ProfileItem) => this.enrichProfile(p, target.id)),
      caredProfiles: this._rawCaredProfiles.map((p: ProfileItem) => this.enrichProfile(p, target.id)),
    });
    wx.showToast({ title: `已切换为「${target.display_name}」`, icon: 'success' });
  },

  // ========== Add / Edit Profile Modal ==========

  buildConditionMap(conditions: string[]): Record<string, boolean> {
    const map: Record<string, boolean> = {};
    CONDITION_OPTIONS.forEach((c) => {
      map[c] = conditions.includes(c);
    });
    return map;
  },

  async openAddProfile() {
    if (!(await this.ensureFamilyConsent('新增家庭成员档案'))) return;
    const form = createEmptyForm();
    this.setData({
      showProfileModal: true,
      isEditing: false,
      form,
      conditionSelectedMap: this.buildConditionMap([]),
    });
  },

  openEditProfile(e: WechatMiniprogram.TouchEvent) {
    const id = Number(e.currentTarget.dataset.id);
    const target = this._rawOwnProfiles.find((p: ProfileItem) => p.id === id);
    if (!target) return;

    const conditions = Array.isArray(target.conditions) ? [...target.conditions] : [];
    this.setData({
      showProfileModal: true,
      isEditing: true,
      form: {
        id: target.id,
        display_name: target.display_name || '',
        relation: getRelationLabel(target.relation),
        birth_year: target.birth_year ? String(target.birth_year) : '',
        conditions,
        target_sys_high: String(target.target_sys_high || 135),
        target_dia_high: String(target.target_dia_high || 85),
        target_sys_low: String(target.target_sys_low || 90),
        target_dia_low: String(target.target_dia_low || 60),
        emergency_phone: target.emergency_phone || '',
        is_default: !!target.is_default,
      },
      conditionSelectedMap: this.buildConditionMap(conditions),
    });
  },

  closeProfileModal() {
    this.setData({ showProfileModal: false });
  },

  noop() {
    // Prevent modal backdrop tap propagation
  },

  onFormInput(e: WechatMiniprogram.Input) {
    const field = String(e.currentTarget.dataset.field || '');
    if (!field) return;
    const value = e.detail.value;
    this.setData({ [`form.${field}`]: value });

    if (field === 'birth_year' && /^\d{4}$/.test(value.trim())) {
      this.autoRecommendTargets(Number(value.trim()), this.data.form.conditions);
    }
  },

  onSelectRelation(e: WechatMiniprogram.TouchEvent) {
    const label = String(e.currentTarget.dataset.label || '').trim();
    if (!label) return;
    const isSame = this.data.form.relation.trim() === label;
    const updates: Record<string, any> = {
      'form.relation': isSame ? '' : label,
    };
    const curName = this.data.form.display_name.trim();
    if (!isSame && !this.data.isEditing && label !== '亲友') {
      if (!curName || RELATION_PRESETS.includes(curName)) {
        updates['form.display_name'] = label;
      }
    }
    this.setData(updates);
  },

  onToggleCondition(e: WechatMiniprogram.TouchEvent) {
    const name = String(e.currentTarget.dataset.name || '');
    if (!name) return;
    const current = [...this.data.form.conditions];
    const idx = current.indexOf(name);
    if (idx >= 0) {
      current.splice(idx, 1);
    } else {
      current.push(name);
    }
    this.setData({
      'form.conditions': current,
      conditionSelectedMap: this.buildConditionMap(current),
    });
    const yearNum = Number(this.data.form.birth_year);
    this.autoRecommendTargets(yearNum > 1900 ? yearNum : 0, current);
  },

  autoRecommendTargets(birthYear: number, conditions: string[]) {
    const currentYear = new Date().getFullYear();
    const age = birthYear > 1900 && birthYear <= currentYear ? currentYear - birthYear : 0;
    let sysHigh = 135;
    let diaHigh = 85;
    if (age >= 80) {
      sysHigh = 150;
      diaHigh = 90;
    } else if (conditions.length > 0) {
      sysHigh = 130;
      diaHigh = 80;
    } else if (age >= 65) {
      sysHigh = 140;
      diaHigh = 90;
    }
    this.setData({
      'form.target_sys_high': String(sysHigh),
      'form.target_dia_high': String(diaHigh),
      'form.target_sys_low': '90',
      'form.target_dia_low': '60',
    });
  },

  applyTargetPreset(e: WechatMiniprogram.TouchEvent) {
    const key = String(e.currentTarget.dataset.key || '');
    const preset = TARGET_PRESETS.find((item) => item.key === key);
    if (!preset) return;
    this.setData({
      'form.target_sys_high': String(preset.sysHigh),
      'form.target_dia_high': String(preset.diaHigh),
      'form.target_sys_low': String(preset.sysLow),
      'form.target_dia_low': String(preset.diaLow),
    });
    wx.showToast({ title: `已设为 ${preset.sysHigh}/${preset.diaHigh}`, icon: 'none' });
  },

  async saveProfile() {
    if (!(await this.ensureFamilyConsent('保存家庭成员档案'))) return;
    const f = this.data.form;
    const displayName = f.display_name.trim();
    if (!displayName) {
      wx.showToast({ title: '请填写成员称呼', icon: 'none' });
      return;
    }

    const sysHigh = Number(f.target_sys_high);
    const diaHigh = Number(f.target_dia_high);
    const sysLow = Number(f.target_sys_low);
    const diaLow = Number(f.target_dia_low);

    if (!sysHigh || sysHigh < 100 || sysHigh > 220 || !diaHigh || diaHigh < 60 || diaHigh > 140) {
      wx.showToast({ title: '请填写合理的控压上限目标', icon: 'none' });
      return;
    }
    if (!sysLow || sysLow < 60 || sysLow >= sysHigh || !diaLow || diaLow < 35 || diaLow >= diaHigh) {
      wx.showToast({ title: '请填写合理的低血压预警下限', icon: 'none' });
      return;
    }

    const birthYearNum = f.birth_year.trim() ? Number(f.birth_year.trim()) : null;
    if (birthYearNum !== null && (birthYearNum < 1900 || birthYearNum > new Date().getFullYear())) {
      wx.showToast({ title: '出生年份格式有误', icon: 'none' });
      return;
    }

    const payload: Record<string, any> = {
      display_name: displayName,
      relation: f.relation.trim(),
      birth_year: birthYearNum !== null ? birthYearNum : 0,
      conditions: f.conditions,
      target_sys_high: sysHigh,
      target_dia_high: diaHigh,
      target_sys_low: sysLow,
      target_dia_low: diaLow,
      emergency_phone: f.emergency_phone.trim(),
    };

    this.setData({ isSavingProfile: true });
    try {
      if (this.data.isEditing && f.id > 0) {
        await request({
          url: `${API_ENDPOINTS.PROFILES}/${f.id}`,
          method: 'PUT',
          data: payload,
        });
        wx.showToast({ title: '档案已更新', icon: 'success' });
      } else {
        await request({
          url: API_ENDPOINTS.PROFILES,
          method: 'POST',
          data: payload,
        });
        wx.showToast({ title: '家庭成员已添加', icon: 'success' });
      }
      this.setData({ showProfileModal: false });
      await this.loadProfiles();
    } catch (err) {
      console.error('Failed to save profile', err);
    } finally {
      this.setData({ isSavingProfile: false });
    }
  },

  deleteProfile(e: WechatMiniprogram.TouchEvent) {
    const id = Number(e.currentTarget.dataset.id);
    const name = String(e.currentTarget.dataset.name || '该档案');
    if (!id) return;

    wx.showModal({
      title: '删除成员档案',
      content: `确定删除「${name}」吗？该成员的血压与用药关联记录将一并清理且无法恢复。`,
      confirmColor: '#cf1322',
      confirmText: '确认删除',
      success: async (res) => {
        if (!res.confirm) return;
        try {
          await request({
            url: `${API_ENDPOINTS.PROFILES}/${id}`,
            method: 'DELETE',
          });
          if (this.data.activeProfileId === id) {
            setActiveProfile(null);
          }
          wx.showToast({ title: '已删除', icon: 'success' });
          await this.loadProfiles();
        } catch (err) {
          console.error('Failed to delete profile', err);
        }
      },
    });
  },

  // ========== Remote Caregiving: Invite Family ==========

  selectInviteProfile(e: WechatMiniprogram.TouchEvent) {
    const id = Number(e.currentTarget.dataset.id);
    const found = this._rawOwnProfiles.find((p: ProfileItem) => p.id === id);
    if (!found) return;
    this.setData({
      inviteProfileId: found.id,
      inviteProfileName: found.display_name,
      generatedCode: '',
      generatedCodeChars: [],
      generatedExpiresText: '',
    });
    this.loadCaregivers(found.id);
  },

  focusInviteForProfile(e: WechatMiniprogram.TouchEvent) {
    this.selectInviteProfile(e);
    wx.pageScrollTo({
      selector: '#care-invite-section',
      duration: 300,
    });
  },

  onSelectInviteRole(e: WechatMiniprogram.TouchEvent) {
    const role = e.currentTarget.dataset.role === 'manager' ? 'manager' : 'viewer';
    this.setData({ inviteRole: role });
  },

  async generateCareCode() {
    if (!(await this.ensureFamilyConsent('生成亲情守护邀请码'))) return;
    const profileId = this.data.inviteProfileId;
    if (!profileId) {
      wx.showToast({ title: '请先选择要守护的档案', icon: 'none' });
      return;
    }

    this.setData({ isGeneratingCode: true });
    try {
      const res = await request<any>({
        url: `${API_ENDPOINTS.PROFILES}/${profileId}/care-code`,
        method: 'POST',
        data: { role: this.data.inviteRole },
      });
      const code = String(res?.code || res?.data?.code || '').trim();
      const expiresAt = res?.expires_at || res?.expiresAt || res?.data?.expires_at || '';
      const expiresText = expiresAt ? `${formatDateTime(parseSafeDate(expiresAt))} 前有效` : '24小时内有效';

      this.setData({
        generatedCode: code,
        generatedCodeChars: code.split(''),
        generatedExpiresText: expiresText,
      });
      wx.showToast({ title: '邀请码已生成', icon: 'success' });
    } catch (err) {
      console.error('Failed to generate care code', err);
    } finally {
      this.setData({ isGeneratingCode: false });
    }
  },

  async copyCareCode() {
    if (!(await this.ensureFamilyConsent('复制亲情守护邀请码'))) return;
    if (!this.data.generatedCode) return;
    wx.setClipboardData({
      data: this.data.generatedCode,
      success: () => wx.showToast({ title: '邀请码已复制', icon: 'success' }),
    });
  },

  unbindCaregiver(e: WechatMiniprogram.TouchEvent) {
    const bindingId = Number(e.currentTarget.dataset.bindingId);
    const label = String(e.currentTarget.dataset.label || '该守护关系');
    if (!bindingId) return;

    wx.showModal({
      title: '解除亲情守护',
      content: `确认解除与「${label}」的守护绑定吗？解除后对方将无法查看该档案数据。`,
      confirmColor: '#cf1322',
      confirmText: '解除绑定',
      success: async (res) => {
        if (!res.confirm) return;
        try {
          await request({
            url: `${API_ENDPOINTS.CARE_UNBIND_PREFIX}/${bindingId}`,
            method: 'DELETE',
          });
          wx.showToast({ title: '已解除绑定', icon: 'success' });
          await this.loadProfiles();
        } catch (err) {
          console.error('Failed to unbind caregiver', err);
        }
      },
    });
  },

  // ========== Remote Caregiving: Import / Bind Profile (Caregiver Side) ==========

  goToCreateShareLink() {
    wx.navigateTo({ url: '/pages/share-link/share-link' });
  },

  goToManageShareLinks() {
    wx.navigateTo({ url: '/pages/share-manage/index' });
  },

  onImportInput(e: WechatMiniprogram.Input) {
    const raw = String(e.detail.value || '');
    this.setData({ importInput: raw });
    this.scheduleInputPreview(raw);
  },

  onImportRemarkInput(e: WechatMiniprogram.Input) {
    this.setData({ importRemark: String(e.detail.value || '') });
  },

  async pasteFromClipboard(arg?: boolean | WechatMiniprogram.TouchEvent) {
    const silent = arg === true;
    if (!silent && !(await this.ensureFamilyConsent('读取剪贴板中的分享信息'))) return;
    wx.getClipboardData({
      success: (res) => {
        const text = String(res.data || '').trim();
        if (!text) {
          if (!silent) {
            wx.showToast({ title: '剪贴板暂无内容', icon: 'none' });
          }
          return;
        }

        const parsed = parseShareInput(text);
        if (silent) {
          if (parsed.kind === 'none' || this.data.importInput.trim()) {
            return;
          }
          this.setData({ importInput: text });
          this.scheduleInputPreview(text, true);
          wx.showToast({ title: '已从剪贴板识别分享内容', icon: 'none' });
          return;
        }

        this.setData({ importInput: text });
        if (parsed.kind === 'none') {
          this._lastPreviewToken = '';
          this.setData({
            previewText: '',
            previewError: '未识别到有效的分享链接或 6 位邀请码，请核对后重试',
            isPreviewing: false,
          });
        } else {
          this.scheduleInputPreview(text, true);
          wx.showToast({ title: '已粘贴，可直接导入或填写备注', icon: 'none' });
        }
      },
      fail: () => {
        if (!silent) {
          wx.showToast({ title: '未能读取剪贴板，请长按输入框手动粘贴', icon: 'none' });
        }
      },
    });
  },

  scheduleInputPreview(raw: string, immediate = false) {
    if (this._previewTimer !== null) {
      clearTimeout(this._previewTimer);
      this._previewTimer = null;
    }

    const parsed = parseShareInput(raw);
    if (parsed.kind === 'none') {
      this._lastPreviewToken = '';
      this.setData({ previewText: '', previewError: '', isPreviewing: false });
      return;
    }

    if (parsed.kind === 'care_code') {
      this._lastPreviewToken = '';
      this.setData({
        previewText: `已识别 6 位亲情守护码：${parsed.code}`,
        previewError: '',
        isPreviewing: false,
      });
      return;
    }

    const token = parsed.token;
    if (this._lastPreviewToken === token && (this.data.previewText || this.data.previewError)) {
      return;
    }

    if (immediate) {
      this.fetchSharePreview(token);
      return;
    }

    this._previewTimer = setTimeout(() => {
      this._previewTimer = null;
      this.fetchSharePreview(token);
    }, 250) as unknown as number;
  },

  async fetchSharePreview(token: string) {
    this._lastPreviewToken = token;
    this.setData({ isPreviewing: true, previewError: '' });
    try {
      const res = await request<{
        suggested_name?: string;
        profile_name?: string;
        share_future_data?: boolean;
      }>({
        url: `${API_ENDPOINTS.SHARE_PREVIEW_PREFIX}/${token}`,
        method: 'GET',
        skipAuth: true,
        showError: false,
      });

      const currentParsed = parseShareInput(this.data.importInput);
      if (currentParsed.kind !== 'share_token' || currentParsed.token !== token) {
        return;
      }

      if (!res?.share_future_data) {
        this.setData({
          previewText: '',
          previewError: '该链接未开启「实时同步后续新数据」，暂不支持导入（可在浏览器看快照）',
        });
        return;
      }

      const targetName = String(res?.suggested_name || res?.profile_name || '家人').trim() || '家人';
      this.setData({
        previewText: `已识别「${targetName}」的实时血压分享，可填写备注后导入`,
        previewError: '',
      });
    } catch (err: any) {
      const currentParsed = parseShareInput(this.data.importInput);
      if (currentParsed.kind !== 'share_token' || currentParsed.token !== token) {
        return;
      }
      const msg = String(err?.data?.error || err?.message || '分享链接无效或已被取消');
      this.setData({
        previewText: '',
        previewError: msg,
      });
    } finally {
      this.setData({ isPreviewing: false });
    }
  },

  async promptAutoBind(code: string) {
    if (!(await this.ensureFamilyConsent('绑定亲情守护邀请码'))) return;
    wx.showModal({
      title: '收到亲情守护邀请',
      content: `家人向您发送了守护邀请码 ${code}，确认立即绑定并查看对方的血压与服药记录吗？`,
      confirmText: '确认绑定',
      cancelText: '稍后再说',
      success: (res) => {
        if (res.confirm) {
          this.setData({ importInput: code }, () => this.submitImport());
        }
      },
    });
  },

  async submitImport() {
    if (!(await this.ensureFamilyConsent('导入家人分享档案'))) return;
    const raw = this.data.importInput.trim();
    const parsed = parseShareInput(raw);
    if (parsed.kind === 'none') {
      wx.showToast({ title: '请粘贴有效的分享链接或 6 位邀请码', icon: 'none' });
      return;
    }

    const remark = this.data.importRemark.trim();
    this.setData({ isImporting: true });
    try {
      if (parsed.kind === 'share_token') {
        const res = await request<any>({
          url: API_ENDPOINTS.SHARE_IMPORT,
          method: 'POST',
          data: { token: parsed.token, remark },
        });
        wx.showToast({
          title: res?.message || '家人数据已导入',
          icon: 'success',
        });
      } else {
        const res = await request<any>({
          url: API_ENDPOINTS.CARE_BIND,
          method: 'POST',
          data: { code: parsed.code, remark },
        });
        wx.showToast({
          title: res?.message || '绑定成功',
          icon: 'success',
        });
      }

      this._lastPreviewToken = '';
      this.setData({
        importInput: '',
        importRemark: '',
        previewText: '',
        previewError: '',
      });
      await this.loadProfiles();
    } catch (err) {
      console.error('Failed to import share or bind care code', err);
    } finally {
      this.setData({ isImporting: false });
    }
  },

  editCareRemark(e: WechatMiniprogram.TouchEvent) {
    const bindingId = Number(e.currentTarget.dataset.bindingId);
    const currentRemark = String(e.currentTarget.dataset.remark || '');
    const displayName = String(e.currentTarget.dataset.name || '家人');
    if (!bindingId) return;

    wx.showModal({
      title: '修改家人备注',
      content: currentRemark || (displayName === '本人' ? '' : displayName),
      editable: true,
      placeholderText: '如：爸爸、妈妈（留空恢复默认名称）',
      confirmText: '保存',
      success: async (res) => {
        if (!res.confirm) return;
        const nextRemark = String(res.content || '').trim();
        try {
          await request({
            url: `${API_ENDPOINTS.CARE_REMARK_PREFIX}/${bindingId}/remark`,
            method: 'PUT',
            data: { remark: nextRemark },
          });
          wx.showToast({ title: '备注已更新', icon: 'success' });
          await this.loadProfiles();
        } catch (err) {
          console.error('Failed to update caregiver remark', err);
        }
      },
    });
  },

  // ========== Cared Family Quick Actions ==========

  viewCaredTrend(e: WechatMiniprogram.TouchEvent) {
    const id = Number(e.currentTarget.dataset.id);
    const target = this._rawCaredProfiles.find((p: ProfileItem) => p.id === id);
    if (!target) return;
    setActiveProfile(target);
    wx.switchTab({ url: '/pages/trend/trend' });
  },

  openCaredReport(e: WechatMiniprogram.TouchEvent) {
    const id = Number(e.currentTarget.dataset.id);
    const target = this._rawCaredProfiles.find((p: ProfileItem) => p.id === id);
    if (!target) return;
    setActiveProfile(target);
    wx.navigateTo({ url: '/pages/share-table/share-table' });
  },

  openCaredRecord(e: WechatMiniprogram.TouchEvent) {
    const id = Number(e.currentTarget.dataset.id);
    const target = this._rawCaredProfiles.find((p: ProfileItem) => p.id === id);
    if (!target) return;
    setActiveProfile(target);
    wx.switchTab({ url: '/pages/record/record' });
  },

  onShareAppMessage() {
    const code = this.data.generatedCode;
    const name = this.data.inviteProfileName || '家人';
    if (code) {
      return {
        title: `邀请你一起守护「${name}」的血压健康（邀请码 ${code}）`,
        path: `/pages/family/index?careCode=${code}`,
        imageUrl: '/assets/share-cover.png',
      };
    }
    return {
      title: '安压宝 - 家庭血压与亲情守护',
      path: '/pages/family/index',
      imageUrl: '/assets/share-cover.png',
    };
  },
});
