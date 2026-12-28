export class SourceRecoveryBudget {
  private attempts = new Map<string, number>();
  take(key: string, limit = 2): boolean {
    const used = this.attempts.get(key) || 0;
    if (used >= limit) return false;
    this.attempts.set(key, used + 1);
    return true;
  }
  healthy(key: string) { this.attempts.delete(key); }
  clear() { this.attempts.clear(); }
}
export function sourceFailureKind(type: string, detail: string, status?: number): string {
  if (type !== 'networkError') return 'media';
  if (status === 401 || status === 403 || status === 410) return 'expired';
  if (status === 0 && /loaderror/i.test(detail)) return 'network_or_cors';
  return 'network';
}
export interface HlsTransferStats {
  loaded: number; buffered: number; downloadKbps: number;
  lastError: string; stage: string; firstFrameMs: number | null;
}
export function newHlsTransferStats(): HlsTransferStats {
  return {loaded:0, buffered:0, downloadKbps:0, lastError:'', stage:'正在读取清单', firstFrameMs:null};
}
