import { useCallback, useEffect, useMemo, useState } from 'react';
import { api } from '../api';
import type { DanmakuComment, DanmakuLoadResult } from '../types';
import {
  clampDanmakuStyle,
  loadDanmakuStyle,
  persistDanmakuStyle,
  type DanmakuStylePrefs,
} from './style';

const ENABLED_KEY = 'mooncast.danmaku.enabled';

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
  const [style, setStyleState] = useState<DanmakuStylePrefs>(() => loadDanmakuStyle());
  const episodeKey = JSON.stringify([title.trim(), fileName.trim()]);
  const [response, setResponse] = useState<{ key: string; value: DanmakuLoadResult } | null>(null);
  const result = response?.key === episodeKey ? response.value : null;
  const [loading, setLoading] = useState(false);

  const setEnabled = useCallback((next: boolean) => {
    setEnabledState(next);
    try {
      localStorage.setItem(ENABLED_KEY, next ? '1' : '0');
    } catch {
      /* ignore */
    }
  }, []);

  const setStyle = useCallback((next: DanmakuStylePrefs) => {
    setStyleState(persistDanmakuStyle(next));
  }, []);

  const setOpacity = useCallback((next: number) => {
    setStyleState((prev) => persistDanmakuStyle(clampDanmakuStyle({ ...prev, opacity: next })));
  }, []);

  useEffect(() => {
    const t = title.trim();
    const f = fileName.trim();
    setResponse(null);
    if (!t && !f) {
      setLoading(false);
      return;
    }
    let cancelled = false;
    const controller = new AbortController();
    setLoading(true);
    api
      .loadDanmaku({ title: t, file_name: f || t }, controller.signal)
      .then((res) => {
        if (!cancelled) setResponse({ key: episodeKey, value: res });
      })
      .catch(() => {
        if (!cancelled) {
          setResponse({ key: episodeKey, value: {
            enabled: false,
            configured: false,
            matched: false,
            count: 0,
            comments: [],
            message: '弹幕加载失败',
          } });
        }
      })
      .finally(() => {
        if (!cancelled) setLoading(false);
      });
    return () => {
      cancelled = true;
      controller.abort();
    };
  }, [title, fileName, episodeKey]);

  const comments: DanmakuComment[] = useMemo(() => result?.comments ?? [], [result]);

  return {
    enabled,
    setEnabled,
    style,
    setStyle,
    opacity: style.opacity,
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
