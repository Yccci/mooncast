import type { SearchProgress, SearchStats } from '../types';

// The final response is authoritative. Never estimate checks from the number
// of returned items: unchecked links may also appear in the result list.
export function formatSearchSummary(stats: SearchStats): string {
  const parts = [`候选 ${stats.total}`];
  if (typeof stats.verified_count === 'number') parts.push(`有效（已验证） ${stats.verified_count}`);
  if (typeof stats.filtered_invalid === 'number') parts.push(`已过滤 ${stats.filtered_invalid}`);
  return parts.join(' · ');
}

interface SearchResponse {
  status: number;
  response: unknown;
}

export async function readSearchProgressResponse(
  res: Response,
  onProgress: (progress: SearchProgress) => void,
  signal?: AbortSignal,
): Promise<SearchResponse> {
  const aborted = () => {
    if (signal?.aborted) throw new DOMException('Search aborted', 'AbortError');
  };
  aborted();
  // Old servers and HTTP errors return ordinary JSON. Never issue a second search.
  if (!res.ok || !res.headers.get('content-type')?.includes('application/x-ndjson')) {
    const response = await res.json().catch(() => null);
    aborted();
    if (res.ok && response === null) throw new Error('搜索响应格式异常，请重试');
    return { status: res.status, response };
  }
  if (!res.body) throw new Error('搜索进度连接不可用，请重试');
  const reader = res.body.getReader();
  const decoder = new TextDecoder();
  let pending = '';
  const parse = (line: string): SearchResponse | undefined => {
    if (!line.trim()) return;
    aborted();
    const event = JSON.parse(line);
    if (event.type === 'progress') {
      const p = event.progress;
      if (p && ['search', 'check', 'organize'].includes(p.stage)) {
        onProgress({ stage: p.stage, total: Number(p.total) || 0, checked: Number(p.checked) || 0,
          valid: Number(p.valid) || 0, invalid: Number(p.invalid) || 0 });
      }
    } else if (event.type === 'result' && typeof event.status === 'number' && event.response != null) {
      return { status: event.status, response: event.response };
    }
  };
  try {
    while (true) {
      aborted();
      const { done, value } = await reader.read();
      aborted();
      pending += done ? decoder.decode() : decoder.decode(value, { stream: true });
      let newline: number;
      while ((newline = pending.indexOf('\n')) !== -1) {
        const line = pending.slice(0, newline);
        pending = pending.slice(newline + 1);
        const result = parse(line);
        if (result) return result;
      }
      if (done) {
        const result = parse(pending);
        if (result) return result;
        break;
      }
    }
    throw new Error('搜索连接中断，请重试');
  } finally {
    // Release the stream even on cancellation, parse error, or an early final event.
    await reader.cancel().catch(() => {});
    reader.releaseLock();
  }
}
