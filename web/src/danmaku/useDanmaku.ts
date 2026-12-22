import { useCallback, useEffect, useMemo, useState } from 'react';
import { api } from '../api';
import type { DanmakuComment, DanmakuLoadResult } from '../types';

const ENABLED_KEY = 'mooncast.danmaku.enabled';
const OPACITY_KEY = 'mooncast.danmaku.opacity';

export function colorToCss(color: number): string {
  const n = (color >>> 0) & 0xffffff;
  return `#${n.toString(16).padStart(6, '0')}`;
}

export function useDanmaku(title: string, fileName: string) {
  const [enabled, setEnabledState] = useState(() => {
    try {
      return localStorage.getItem(ENABLED_KEY) !== '0';
    } catch {
      return true;
    }
  });
  const [opacity, setOpacityState] = useState(() => {
    try {
      const n = Number(localStorage.getItem(OPACITY_KEY));
      return Number.isFinite(n) && n >= 0.2 && n <= 1 ? n : 0.9;
    } catch {
      return 0.9;
    }
  });
  const [result, setResult] = useState<DanmakuLoadResult | null>(null);
  const [loading, setLoading] = useState(false);

  const setEnabled = useCallback((next: boolean) => {
    setEnabledState(next);
    try {
      localStorage.setItem(ENABLED_KEY, next ? '1' : '0');
    } catch {
      /* ignore */
    }
  }, []);

  const setOpacity = useCallback((next: number) => {
    const v = Math.max(0.2, Math.min(1, next));
    setOpacityState(v);
    try {
      localStorage.setItem(OPACITY_KEY, String(v));
    } catch {
      /* ignore */
    }
  }, []);

  useEffect(() => {
    const t = title.trim();
    const f = fileName.trim();
    if (!t && !f) {
      setResult(null);
      return;
    }
    let cancelled = false;
    setLoading(true);
    api
      .loadDanmaku({ title: t, file_name: f || t })
      .then((res) => {
        if (!cancelled) setResult(res);
      })
      .catch(() => {
        if (!cancelled) {
          setResult({
            enabled: false,
            configured: false,
            matched: false,
            count: 0,
            comments: [],
            message: '弹幕加载失败',
          });
        }
      })
      .finally(() => {
        if (!cancelled) setLoading(false);
      });
    return () => {
      cancelled = true;
    };
  }, [title, fileName]);

  const comments: DanmakuComment[] = useMemo(() => result?.comments ?? [], [result]);

  return {
    enabled,
    setEnabled,
    opacity,
    setOpacity,
    result,
    loading,
    comments,
    matched: Boolean(result?.matched),
    count: result?.count ?? 0,
    configured: Boolean(result?.configured),
    serverEnabled: Boolean(result?.enabled),
  };
}
