export type ParsedShareInput =
  | { kind: 'share_token'; token: string }
  | { kind: 'care_code'; code: string }
  | { kind: 'none' };

export function extractShareToken(raw: string): string {
  const trimmed = String(raw || '').trim();
  if (!trimmed) return '';

  const pathMatch = trimmed.match(/\/share\/(?:html|view)\/([a-f0-9]{16,64})/i);
  if (pathMatch && pathMatch[1]) {
    return pathMatch[1].toLowerCase();
  }

  const queryMatch = trimmed.match(/[?&]token=([a-f0-9]{16,64})/i);
  if (queryMatch && queryMatch[1]) {
    return queryMatch[1].toLowerCase();
  }

  if (/^[a-f0-9]{16,64}$/i.test(trimmed)) {
    return trimmed.toLowerCase();
  }

  const inlineMatch = trimmed.match(/(?:^|[^a-f0-9])([a-f0-9]{32})(?:$|[^a-f0-9])/i);
  if (inlineMatch && inlineMatch[1]) {
    return inlineMatch[1].toLowerCase();
  }

  return '';
}

export function parseShareInput(raw: string): ParsedShareInput {
  const token = extractShareToken(raw);
  if (token) {
    return { kind: 'share_token', token };
  }

  const trimmed = String(raw || '').trim();
  if (/^\d{6}$/.test(trimmed)) {
    return { kind: 'care_code', code: trimmed };
  }

  const codeMatch = trimmed.match(/(?:^|\D)(\d{6})(?:\D|$)/);
  if (codeMatch && codeMatch[1]) {
    return { kind: 'care_code', code: codeMatch[1] };
  }

  return { kind: 'none' };
}
