export interface BPTargets {
  sysHigh: number;
  diaHigh: number;
  sysLow: number;
  diaLow: number;
}

export interface BPLevelInfo {
  level: number;
  text: string;
  color: string;
  bgColor: string;
  detail: string;
  isCritical: boolean;
  isHypotension: boolean;
  pulsePressure: number;
  highPulsePressure: boolean;
}

export const DEFAULT_BP_TARGETS: BPTargets = {
  sysHigh: 135,
  diaHigh: 85,
  sysLow: 90,
  diaLow: 60,
};

function pad2(n: number): string {
  return n < 10 ? `0${n}` : `${n}`;
}

/**
 * iOS-safe date parser.
 * Converts "YYYY-MM-DD HH:mm(:ss)" or local ISO without TZ into slash format
 * so iOS Safari / WeChat JS engine parses reliably in local time.
 * Also handles RFC3339 strings with Z or ±HH:MM offsets cleanly.
 */
export function parseSafeDate(input: string | number | Date): Date {
  if (input instanceof Date) {
    return isNaN(input.getTime()) ? new Date() : new Date(input.getTime());
  }
  if (typeof input === 'number') {
    const d = new Date(input);
    return isNaN(d.getTime()) ? new Date() : d;
  }

  const raw = String(input || '').trim();
  if (!raw) return new Date();

  // Local date or date+time with space or T (no timezone suffix)
  if (/^\d{4}-\d{2}-\d{2}([\sT]\d{2}:\d{2}(:\d{2})?)?$/.test(raw)) {
    const normalized = raw.replace('T', ' ').replace(/-/g, '/');
    const d = new Date(normalized);
    if (!isNaN(d.getTime())) return d;
  }

  // RFC3339 with timezone (Z or ±HH:MM); truncate fractional seconds > 3 digits for older iOS
  const isoNormalized = raw.replace(/(\.\d{3})\d+/, '$1');
  const dIso = new Date(isoNormalized);
  if (!isNaN(dIso.getTime())) return dIso;

  // Fallback
  const fallback = raw
    .replace('T', ' ')
    .replace(/-/g, '/')
    .replace(/\.\d+/, '')
    .replace(/Z$/, '');
  const dFallback = new Date(fallback);
  return isNaN(dFallback.getTime()) ? new Date() : dFallback;
}

export function formatDateKey(input: string | number | Date): string {
  const d = parseSafeDate(input);
  return `${d.getFullYear()}-${pad2(d.getMonth() + 1)}-${pad2(d.getDate())}`;
}

export function formatMonthDay(input: string | number | Date): string {
  const d = parseSafeDate(input);
  return `${pad2(d.getMonth() + 1)}-${pad2(d.getDate())}`;
}

export function formatTimeHM(input: string | number | Date): string {
  const d = parseSafeDate(input);
  return `${pad2(d.getHours())}:${pad2(d.getMinutes())}`;
}

export function formatDateTime(input: string | number | Date): string {
  const d = parseSafeDate(input);
  return `${formatDateKey(d)} ${formatTimeHM(d)}`;
}

export function getTimePeriodLabel(hour: number): string {
  const h = ((Math.floor(hour) % 24) + 24) % 24;
  if (h >= 5 && h < 11) return '清晨';
  if (h >= 11 && h < 14) return '中午';
  if (h >= 14 && h < 18) return '下午';
  if (h >= 18 && h < 22) return '晚上';
  return '夜间';
}

export function evaluateBP(
  systolic: number,
  diastolic: number,
  targets?: Partial<BPTargets>
): BPLevelInfo {
  const sysHigh = targets?.sysHigh && targets.sysHigh > 0 ? targets.sysHigh : DEFAULT_BP_TARGETS.sysHigh;
  const diaHigh = targets?.diaHigh && targets.diaHigh > 0 ? targets.diaHigh : DEFAULT_BP_TARGETS.diaHigh;
  const sysLow = targets?.sysLow && targets.sysLow > 0 ? targets.sysLow : DEFAULT_BP_TARGETS.sysLow;
  const diaLow = targets?.diaLow && targets.diaLow > 0 ? targets.diaLow : DEFAULT_BP_TARGETS.diaLow;

  const pulsePressure = systolic - diastolic;
  const highPulsePressure = pulsePressure > 60;
  const isCritical = systolic >= 180 || diastolic >= 110;
  const isHypotension = !isCritical && (systolic < sysLow || diastolic < diaLow);

  if (isCritical) {
    return {
      level: 3,
      text: '危急偏高',
      color: '#cf1322',
      bgColor: '#fff1f0',
      detail: '血压显著偏高，请立即静坐休息5分钟后复测；如伴有头晕、胸闷、胸痛或视物模糊，请及时就医。',
      isCritical: true,
      isHypotension: false,
      pulsePressure,
      highPulsePressure,
    };
  }

  if (isHypotension) {
    const extra = systolic >= sysHigh
      ? '同时收缩压偏高、脉压差较大，建议记录后咨询医生。'
      : '起身请放慢动作防止头晕跌倒，可静坐5分钟后复测；若近期调整过降压药，请联系医生。';
    return {
      level: -2,
      text: '偏低预警',
      color: '#722ed1',
      bgColor: '#f9f0ff',
      detail: `血压低于安全下限（${sysLow}/${diaLow}），${extra}`,
      isCritical: false,
      isHypotension: true,
      pulsePressure,
      highPulsePressure,
    };
  }

  if (systolic >= 160 || diastolic >= 100) {
    return {
      level: 2,
      text: '中度偏高',
      color: '#fa541c',
      bgColor: '#fff2e8',
      detail: '血压中度偏高，建议静坐5分钟后复测一次，按时服药并在近期复诊评估降压方案。',
      isCritical: false,
      isHypotension: false,
      pulsePressure,
      highPulsePressure,
    };
  }

  if (systolic >= sysHigh || diastolic >= diaHigh) {
    const isolatedDia = systolic < sysHigh && diastolic >= diaHigh;
    return {
      level: 1,
      text: '轻度偏高',
      color: '#d48806',
      bgColor: '#fffbe6',
      detail: isolatedDia
        ? `低压超过个人目标（${sysHigh}/${diaHigh}），注意减少熬夜、压力和重盐饮食，继续规律监测。`
        : `超出个人控压目标（${sysHigh}/${diaHigh}），建议注意清淡饮食、规律作息并持续观察。`,
      isCritical: false,
      isHypotension: false,
      pulsePressure,
      highPulsePressure,
    };
  }

  if (systolic >= 120 || diastolic >= 80) {
    return {
      level: 0,
      text: '达标正常高值',
      color: '#1677ff',
      bgColor: '#e6f4ff',
      detail: `在个人控压目标（<${sysHigh}/${diaHigh}）以内，继续保持健康生活方式与规律测量。`,
      isCritical: false,
      isHypotension: false,
      pulsePressure,
      highPulsePressure,
    };
  }

  return {
    level: -1,
    text: '正常达标',
    color: '#389e0d',
    bgColor: '#f6ffed',
    detail: '血压控制理想，请继续保持良好的饮食、作息和用药习惯。',
    isCritical: false,
    isHypotension: false,
    pulsePressure,
    highPulsePressure,
  };
}

/**
 * Strictly computes average heart rate ignoring null / undefined / <= 0 values.
 */
export function averageHeartRate(
  records: Array<{ heart_rate?: number | null; heartRate?: number | null }>
): number | null {
  if (!Array.isArray(records) || records.length === 0) return null;
  let sum = 0;
  let count = 0;
  for (const r of records) {
    if (!r) continue;
    const raw = r.heart_rate !== undefined && r.heart_rate !== null ? r.heart_rate : r.heartRate;
    if (raw === undefined || raw === null) continue;
    const val = Number(raw);
    if (Number.isFinite(val) && val > 0) {
      sum += val;
      count += 1;
    }
  }
  return count > 0 ? Math.round(sum / count) : null;
}

export function parseTags(raw: any): string[] {
  if (!raw) return [];
  if (Array.isArray(raw)) {
    return raw.map((item) => String(item || '').trim()).filter(Boolean);
  }
  if (typeof raw === 'string') {
    const trimmed = raw.trim();
    if (!trimmed) return [];
    if (trimmed.startsWith('[')) {
      try {
        const parsed = JSON.parse(trimmed);
        if (Array.isArray(parsed)) {
          return parsed.map((item) => String(item || '').trim()).filter(Boolean);
        }
      } catch {
        // fall through to delimiter split
      }
    }
    return trimmed
      .split(/[,，]/)
      .map((item) => item.trim())
      .filter(Boolean);
  }
  return [];
}

/**
 * Deterministically merges consecutive BP records within `windowMinutes` of each session anchor.
 * Always sorts ascending by `measured_at` first so chart and list always produce identical sessions.
 */
export function mergeRecordsBySession<
  T extends {
    systolic: number;
    diastolic: number;
    heart_rate?: number | null;
    measured_at: string;
    tags?: any;
    note?: string;
  }
>(
  records: T[],
  enabled: boolean,
  windowMinutes = 15,
  descending = false
): Array<T & { _mergedCount?: number; _originalRecords?: T[] }> {
  if (!Array.isArray(records) || records.length === 0) return [];

  const sorted = [...records].sort(
    (a, b) => parseSafeDate(a.measured_at).getTime() - parseSafeDate(b.measured_at).getTime()
  );

  if (!enabled) {
    const result = sorted.map((item) => ({
      ...item,
      _mergedCount: 1,
      _originalRecords: [item],
    }));
    return descending ? result.reverse() : result;
  }

  const windowMs = Math.max(1, windowMinutes) * 60 * 1000;
  const groups: T[][] = [];
  let currentGroup: T[] = [];
  let anchorTime = 0;

  for (const rec of sorted) {
    const ts = parseSafeDate(rec.measured_at).getTime();
    if (currentGroup.length === 0) {
      currentGroup = [rec];
      anchorTime = ts;
    } else if (ts - anchorTime <= windowMs) {
      currentGroup.push(rec);
    } else {
      groups.push(currentGroup);
      currentGroup = [rec];
      anchorTime = ts;
    }
  }
  if (currentGroup.length > 0) {
    groups.push(currentGroup);
  }

  const merged: Array<T & { _mergedCount?: number; _originalRecords?: T[] }> = groups.map((group) => {
    if (group.length === 1) {
      return {
        ...group[0],
        _mergedCount: 1,
        _originalRecords: [group[0]],
      };
    }

    const avgSys = Math.round(
      group.reduce((sum, item) => sum + Number(item.systolic || 0), 0) / group.length
    );
    const avgDia = Math.round(
      group.reduce((sum, item) => sum + Number(item.diastolic || 0), 0) / group.length
    );
    const avgHR = averageHeartRate(group);

    const tagSet = new Set<string>();
    const noteList: string[] = [];
    for (const item of group) {
      parseTags(item.tags).forEach((t) => tagSet.add(t));
      const trimmedNote = String(item.note || '').trim();
      if (trimmedNote && !noteList.includes(trimmedNote)) {
        noteList.push(trimmedNote);
      }
    }

    const latest = group[group.length - 1];
    return {
      ...latest,
      systolic: avgSys,
      diastolic: avgDia,
      heart_rate: avgHR,
      tags: Array.from(tagSet),
      note: noteList.join('；'),
      _mergedCount: group.length,
      _originalRecords: [...group],
    };
  });

  return descending ? merged.reverse() : merged;
}
