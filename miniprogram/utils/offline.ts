import { API_ENDPOINTS } from '../config';
import { request } from './request';

export interface OfflineBPRecord {
  idempotencyKey: string;
  payload: Record<string, any>;
  queuedAt: number;
}

const OFFLINE_QUEUE_KEY = 'offline_bp_queue';

let activeSyncPromise: Promise<{ synced: number; remaining: number }> | null = null;

export function getOfflineQueue(): OfflineBPRecord[] {
  try {
    const raw = wx.getStorageSync(OFFLINE_QUEUE_KEY);
    return Array.isArray(raw) ? raw : [];
  } catch {
    return [];
  }
}

function saveOfflineQueue(items: OfflineBPRecord[]): void {
  try {
    if (items.length === 0) {
      wx.removeStorageSync(OFFLINE_QUEUE_KEY);
    } else {
      wx.setStorageSync(OFFLINE_QUEUE_KEY, items);
    }
  } catch {
    // ignore
  }
}

export function getOfflineQueueCount(): number {
  return getOfflineQueue().length;
}

export function enqueueOfflineRecord(
  payload: Record<string, any>,
  idempotencyKey: string
): number {
  const queue = getOfflineQueue();
  if (!queue.some((item) => item.idempotencyKey === idempotencyKey)) {
    queue.push({
      idempotencyKey,
      payload,
      queuedAt: Date.now(),
    });
    saveOfflineQueue(queue);
  }
  return queue.length;
}

export function syncOfflineQueue(): Promise<{ synced: number; remaining: number }> {
  if (activeSyncPromise) {
    return activeSyncPromise;
  }

  activeSyncPromise = (async () => {
    const queue = getOfflineQueue();
    if (queue.length === 0) {
      return { synced: 0, remaining: 0 };
    }

    let synced = 0;
    const remaining: OfflineBPRecord[] = [];
    let networkBroken = false;

    for (const item of queue) {
      if (networkBroken) {
        remaining.push(item);
        continue;
      }

      try {
        await request({
          url: API_ENDPOINTS.RECORDS,
          method: 'POST',
          idempotencyKey: item.idempotencyKey,
          data: item.payload,
          showError: false,
        });
        synced += 1;
      } catch (err: any) {
        const status = Number(err?.statusCode || 0);
        // 409 means duplicate / already recorded
        if (status === 409) {
          synced += 1;
          continue;
        }
        // Network error or server unavailable: keep this and rest in queue
        remaining.push(item);
        if (!status || status >= 500 || status === 401) {
          networkBroken = true;
        }
      }
    }

    saveOfflineQueue(remaining);
    return { synced, remaining: remaining.length };
  })().finally(() => {
    activeSyncPromise = null;
  });

  return activeSyncPromise;
}
