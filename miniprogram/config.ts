export const API_BASE_URL = 'https://bbflow.quant67.com/api';

// export const API_BASE_URL = 'http://localhost:3000/api';

export const API_BASE_ORIGIN = API_BASE_URL.replace(/\/api$/, '');

export const buildApiUrl = (path: string) => {
  if (!path) return API_BASE_URL;
  if (/^https?:\/\//.test(path)) return path;
  return `${API_BASE_URL}${path.startsWith('/') ? path : `/${path}`}`;
};

export const DEFAULT_LIMITS = {
  DATA_ENTRIES: 30, // per day
  OCR_TIMES: 30,    // per day
};

export const ADMIN_DAILY_LIMITS = {
  DATA_ENTRIES: 100,
  OCR_TIMES: 1000,
};

export const API_ENDPOINTS = {
  AUTH_LOGIN: `/auth/login`,
  OCR_RECOGNIZE: `/ocr/recognize`,
  OCR_VERIFY: `/ocr/verify`,
  FEEDBACK: `/feedback`,
  USER_INFO: `/auth/me`,
  USER_PREFERENCES: `/auth/preferences`,
  PROFILES: `/profiles`,
  CARE_BIND: `/care/bind`,
  CARE_UNBIND_PREFIX: `/care`,
  CARE_REMARK_PREFIX: `/care`,
  ADMIN_TICKETS: `/admin/tickets`,
  ADMIN_USER_SEARCH: `/admin/users/search`,
  ADMIN_ANALYTICS: `/admin/analytics`,
  RECORDS: `/records`,
  INSIGHTS: `/insights`,
  MEDICATIONS: `/medications`,
  MEDICATION_LOG: `/medications/log`,
  MEDICATION_ADHERENCE: `/medications/adherence`,
  REMINDER_PREFS: `/reminders/prefs`,
  REMINDER_SUBSCRIBE_GRANT: `/reminders/subscribe-grant`,
  SHARE_GENERATE_TOKEN: `/share/generate-token`,
  SHARE_LIST: `/share/list`,
  SHARE_REMARK_PREFIX: `/share/remark`,
  SHARE_REVOKE_PREFIX: `/share/revoke`,
  SHARE_IMPORT: `/share/import`,
  SHARE_PREVIEW_PREFIX: `/share/preview`,
  EXPORT_JSON: `/export/json`,
  EXPORT_CSV: `/export/csv`,
  DELETE_ACCOUNT: `/account`,
  TICKETS: `/tickets`,
};
