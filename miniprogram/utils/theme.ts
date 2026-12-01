import { API_ENDPOINTS } from '../config';
import { BPTargets, DEFAULT_BP_TARGETS } from './bp';
import { request } from './request';

export interface ProfileLatestBP {
  systolic: number;
  diastolic: number;
  heart_rate?: number | null;
  measured_at: string;
}

export interface ProfileItem {
  id: number;
  owner_openid: string;
  display_name: string;
  relation: string;
  birth_year?: number | null;
  target_sys_high: number;
  target_dia_high: number;
  target_sys_low: number;
  target_dia_low: number;
  conditions: string[];
  emergency_phone: string;
  is_default: boolean;
  role: 'owner' | 'manager' | 'viewer';
  binding_id?: number | null;
  remark?: string;
  origin_display_name?: string;
  source?: string;
  latest_bp?: ProfileLatestBP | null;
  today_measured?: boolean;
  today_med_taken?: number;
  today_med_total?: number;
}

const UI_MODE_STORAGE_KEY = 'ui_mode';
const ACTIVE_PROFILE_STORAGE_KEY = 'active_profile';
const CACHED_PROFILES_STORAGE_KEY = 'cached_profiles_bundle';

export function isElderMode(): boolean {
  try {
    return wx.getStorageSync(UI_MODE_STORAGE_KEY) === 'elder';
  } catch {
    return false;
  }
}

export function setElderMode(enabled: boolean): void {
  const mode = enabled ? 'elder' : 'standard';
  try {
    wx.setStorageSync(UI_MODE_STORAGE_KEY, mode);
  } catch {
    // ignore storage errors
  }

  const token = wx.getStorageSync('token');
  if (token) {
    request({
      url: API_ENDPOINTS.USER_PREFERENCES,
      method: 'PUT',
      data: { ui_mode: mode },
      showError: false,
    }).catch(() => {
      // Best-effort server sync; local storage remains source of truth offline
    });
  }
}

export function applyServerUIMode(uiMode?: string | null): boolean {
  if (uiMode !== 'elder' && uiMode !== 'standard') {
    return isElderMode();
  }
  const local = wx.getStorageSync(UI_MODE_STORAGE_KEY);
  if (!local) {
    try {
      wx.setStorageSync(UI_MODE_STORAGE_KEY, uiMode);
    } catch {
      // ignore
    }
    return uiMode === 'elder';
  }
  return local === 'elder';
}

export function getActiveProfile(): ProfileItem | null {
  try {
    const cached = wx.getStorageSync(ACTIVE_PROFILE_STORAGE_KEY);
    if (cached && typeof cached === 'object' && Number(cached.id) > 0) {
      return cached as ProfileItem;
    }
    return null;
  } catch {
    return null;
  }
}

export function setActiveProfile(p: ProfileItem | null): void {
  try {
    if (p && Number(p.id) > 0) {
      wx.setStorageSync(ACTIVE_PROFILE_STORAGE_KEY, p);
    } else {
      wx.removeStorageSync(ACTIVE_PROFILE_STORAGE_KEY);
    }
  } catch {
    // ignore
  }
}

export function getActiveProfileId(): number {
  const active = getActiveProfile();
  return active ? Number(active.id) : 0;
}

export function getProfileTargets(p?: ProfileItem | null): BPTargets {
  const profile = p !== undefined ? p : getActiveProfile();
  if (!profile) {
    return { ...DEFAULT_BP_TARGETS };
  }
  return {
    sysHigh: profile.target_sys_high > 0 ? profile.target_sys_high : DEFAULT_BP_TARGETS.sysHigh,
    diaHigh: profile.target_dia_high > 0 ? profile.target_dia_high : DEFAULT_BP_TARGETS.diaHigh,
    sysLow: profile.target_sys_low > 0 ? profile.target_sys_low : DEFAULT_BP_TARGETS.sysLow,
    diaLow: profile.target_dia_low > 0 ? profile.target_dia_low : DEFAULT_BP_TARGETS.diaLow,
  };
}

export function getCachedProfilesBundle(): {
  ownProfiles: ProfileItem[];
  caredProfiles: ProfileItem[];
} {
  try {
    const raw = wx.getStorageSync(CACHED_PROFILES_STORAGE_KEY);
    if (raw && typeof raw === 'object') {
      return {
        ownProfiles: Array.isArray(raw.ownProfiles) ? raw.ownProfiles : [],
        caredProfiles: Array.isArray(raw.caredProfiles) ? raw.caredProfiles : [],
      };
    }
  } catch {
    // ignore
  }
  return { ownProfiles: [], caredProfiles: [] };
}

interface ProfilesResponse {
  own_profiles?: ProfileItem[];
  cared_profiles?: ProfileItem[];
  data?: {
    own_profiles?: ProfileItem[];
    cared_profiles?: ProfileItem[];
  };
}

export async function fetchAndSyncProfiles(): Promise<{
  ownProfiles: ProfileItem[];
  caredProfiles: ProfileItem[];
  activeProfile: ProfileItem | null;
}> {
  const res = await request<ProfilesResponse>({
    url: API_ENDPOINTS.PROFILES,
    method: 'GET',
    showError: false,
  });

  const ownProfiles = res.own_profiles || res.data?.own_profiles || [];
  const caredProfiles = res.cared_profiles || res.data?.cared_profiles || [];
  const allProfiles = [...ownProfiles, ...caredProfiles];

  try {
    wx.setStorageSync(CACHED_PROFILES_STORAGE_KEY, { ownProfiles, caredProfiles });
  } catch {
    // ignore
  }

  const cachedActive = getActiveProfile();
  let activeProfile: ProfileItem | null = null;
  if (cachedActive) {
    activeProfile = allProfiles.find((item) => item.id === cachedActive.id) || null;
  }
  if (!activeProfile) {
    activeProfile =
      ownProfiles.find((item) => item.is_default) ||
      ownProfiles[0] ||
      caredProfiles[0] ||
      null;
  }

  setActiveProfile(activeProfile);
  return { ownProfiles, caredProfiles, activeProfile };
}
