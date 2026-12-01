import type { DownloadRow, DownloadsResponse } from '@/types';

export class AuthRequiredError extends Error {
  constructor(message = 'Sign-in required to access VideoFetch.') {
    super(message);
    this.name = 'AuthRequiredError';
  }
}

export function isAuthRequiredError(error: unknown): error is AuthRequiredError {
  return error instanceof AuthRequiredError;
}

export function normalizeBaseUrl(input: string): string {
  return input.replace(/\/+$/, '');
}

function endpoint(baseUrl: string, path: string): string {
  return `${normalizeBaseUrl(baseUrl)}${path}`;
}

function isAuthChallengeResponse(response: Response): boolean {
  if (response.type === 'opaqueredirect' || (response.status >= 300 && response.status < 400)) {
    return true;
  }

  const wwwAuth = response.headers.get('www-authenticate')?.toLowerCase() ?? '';
  if (wwwAuth.includes('cloudflare-access')) {
    return true;
  }

  const contentType = response.headers.get('content-type')?.toLowerCase() ?? '';
  if ((response.status === 401 || response.status === 403) && !contentType.includes('application/json')) {
    return true;
  }

  return false;
}

async function requestJson<T>(url: string, init?: RequestInit): Promise<T> {
  const headers = new Headers(init?.headers);
  if (init?.body !== undefined && !headers.has('Content-Type')) {
    headers.set('Content-Type', 'application/json');
  }

  const response = await fetch(url, {
    ...init,
    credentials: 'include',
    redirect: 'manual',
    headers
  });

  if (isAuthChallengeResponse(response)) {
    throw new AuthRequiredError();
  }

  const contentType = response.headers.get('content-type')?.toLowerCase() ?? '';
  if (!contentType.includes('application/json')) {
    if (response.ok && contentType.includes('text/html')) {
      throw new AuthRequiredError();
    }

    if (!response.ok) {
      throw new Error(`HTTP ${response.status}`);
    }

    throw new Error(`Unexpected response (${response.status})`);
  }

  const payload = (await response.json()) as T & { message?: string; status?: string };
  if (!response.ok) {
    throw new Error(payload.message || `Request failed (${response.status})`);
  }

  return payload;
}

export async function checkHealth(baseUrl: string): Promise<string> {
  const response = await fetch(endpoint(baseUrl, '/healthz'), {
    credentials: 'include',
    redirect: 'manual'
  });

  if (isAuthChallengeResponse(response)) {
    throw new AuthRequiredError();
  }

  if (!response.ok) {
    throw new Error(`HTTP ${response.status}`);
  }

  const contentType = response.headers.get('content-type')?.toLowerCase() ?? '';
  if (contentType.includes('text/html')) {
    throw new AuthRequiredError();
  }

  const body = (await response.text()).trim();
  if (body !== 'ok') {
    throw new Error(`Unexpected health response: ${body || '(empty)'}`);
  }

  return body;
}

export async function fetchDownloads(
  baseUrl: string,
  options: {
    limit?: number;
    offset?: number;
    status?: string;
    sort?: 'created_at' | 'date' | 'updated_at' | 'title' | 'status';
    order?: 'asc' | 'desc';
  } = {}
): Promise<DownloadRow[]> {
  const query = new URLSearchParams();
  if (options.limit && options.limit > 0) query.set('limit', String(options.limit));
  if (options.offset && options.offset > 0) query.set('offset', String(options.offset));
  if (options.status) query.set('status', options.status);
  if (options.sort) query.set('sort', options.sort);
  if (options.order) query.set('order', options.order);
  const suffix = query.toString() ? `?${query.toString()}` : '';
  const data = await requestJson<DownloadsResponse>(endpoint(baseUrl, `/api/downloads${suffix}`));
  return data.downloads || [];
}

export async function enqueueSingle(baseUrl: string, url: string): Promise<void> {
  await requestJson(endpoint(baseUrl, '/api/download_single'), {
    method: 'POST',
    body: JSON.stringify({ url })
  });
}

export async function removeRecord(baseUrl: string, id: number): Promise<void> {
  await requestJson(endpoint(baseUrl, '/api/remove'), {
    method: 'DELETE',
    body: JSON.stringify({ id })
  });
}

export async function deleteRecord(baseUrl: string, id: number): Promise<void> {
  await requestJson(endpoint(baseUrl, '/api/delete'), {
    method: 'DELETE',
    body: JSON.stringify({ id })
  });
}

export async function clearHistory(baseUrl: string): Promise<number> {
  const payload = await requestJson<{ count?: number }>(endpoint(baseUrl, '/api/history/clear'), {
    method: 'DELETE'
  });
  return typeof payload.count === 'number' ? payload.count : 0;
}

export async function controlAction(
  baseUrl: string,
  action: 'pause' | 'resume' | 'cancel' | 'play',
  id: number
): Promise<void> {
  await requestJson(endpoint(baseUrl, `/api/control/${action}`), {
    method: 'POST',
    body: JSON.stringify({ id })
  });
}

export function wsUrl(baseUrl: string, limit = 200): string {
  const normalized = normalizeBaseUrl(baseUrl);
  const parsed = new URL(normalized);
  parsed.protocol = parsed.protocol === 'https:' ? 'wss:' : 'ws:';
  parsed.pathname = '/api/ws/downloads';
  parsed.searchParams.set('limit', String(limit));
  parsed.searchParams.set('sort', 'updated_at');
  parsed.searchParams.set('order', 'desc');
  return parsed.toString();
}

export type WsSnapshot = {
  type: 'snapshot';
  downloads: DownloadRow[];
  at: string;
};

export type WsDiff = {
  type: 'diff';
  upserts: DownloadRow[];
  deletes: number[];
  at: string;
};

export type WsHeartbeat = {
  type: 'heartbeat';
  at: string;
};

export type WsMessage = WsSnapshot | WsDiff | WsHeartbeat;

export function decodeWsMessage(raw: string): WsMessage | null {
  try {
    const data = JSON.parse(raw) as WsMessage;
    if (data.type === 'snapshot' && Array.isArray(data.downloads)) {
      return data;
    }

    if (data.type === 'diff' && Array.isArray(data.upserts) && Array.isArray(data.deletes)) {
      return data;
    }

    if (data.type === 'heartbeat') {
      return data;
    }
  } catch {
    return null;
  }

  return null;
}
