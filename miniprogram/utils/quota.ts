/** Show friendly notice when daily anti-abuse limit is reached */
export function showQuotaNotice(message?: string) {
  wx.showModal({
    title: '温馨提示',
    content: message || '今日可用次数已达上限，您仍可直接手动输入或明日继续使用。',
    showCancel: false,
    confirmText: '知道了',
  });
}

export function isQuotaError(err: any): boolean {
  const msg = String(err?.message || err?.data?.message || err?.data?.error || '');
  return /上限|quota/i.test(msg) || (err?.statusCode === 403 && /上限/.test(msg));
}
