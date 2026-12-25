// Density presets are shared by all player implementations. "Unlimited"
// removes quantity/rate caps, not collision and duplicate protection.
export const DANMAKU_DENSITIES = [
  { label: '低', max: 5, rate: 1 },
  { label: '适中', max: 12, rate: 3 },
  { label: '高', max: 20, rate: 5 },
  { label: '极高', max: 40, rate: 10 },
  { label: '不限', max: Infinity, rate: Infinity },
] as const;

export interface DanmakuStylePrefs {
  density: number;
  fontScale: number;
  area: number;
  speed: number;
  opacity: number;
}

export const DEFAULT_DANMAKU_STYLE: DanmakuStylePrefs = {
  density: 1,
  fontScale: 1,
  area: 0.5,
  speed: 1,
  opacity: 0.9,
};

export const DANMAKU_STYLE_STORAGE_KEY = 'mooncast.danmaku.style';
const LEGACY_OPACITY_KEY = 'mooncast.danmaku.opacity';

export function clampDanmakuStyle(raw: Partial<DanmakuStylePrefs> | null | undefined): DanmakuStylePrefs {
  const n = (v: unknown, fallback: number, min: number, max: number) => {
    const x = typeof v === 'number' ? v : Number(v);
    return Number.isFinite(x) ? Math.min(max, Math.max(min, x)) : fallback;
  };
  return {
    density: Math.round(n(raw?.density, DEFAULT_DANMAKU_STYLE.density, 0, 4)),
    fontScale: n(raw?.fontScale, DEFAULT_DANMAKU_STYLE.fontScale, 0.6, 2),
    area: n(raw?.area, DEFAULT_DANMAKU_STYLE.area, 0.25, 1),
    speed: n(raw?.speed, DEFAULT_DANMAKU_STYLE.speed, 0.5, 2),
    opacity: n(raw?.opacity, DEFAULT_DANMAKU_STYLE.opacity, 0.2, 1),
  };
}

export function loadDanmakuStyle(): DanmakuStylePrefs {
  try {
    const raw = localStorage.getItem(DANMAKU_STYLE_STORAGE_KEY);
    if (raw) return clampDanmakuStyle(JSON.parse(raw) as Partial<DanmakuStylePrefs>);
    const legacy = Number(localStorage.getItem(LEGACY_OPACITY_KEY));
    if (Number.isFinite(legacy)) {
      return clampDanmakuStyle({ ...DEFAULT_DANMAKU_STYLE, opacity: legacy });
    }
  } catch {
    /* ignore */
  }
  return { ...DEFAULT_DANMAKU_STYLE };
}

export function persistDanmakuStyle(next: DanmakuStylePrefs): DanmakuStylePrefs {
  const clamped = clampDanmakuStyle(next);
  try {
    localStorage.setItem(DANMAKU_STYLE_STORAGE_KEY, JSON.stringify(clamped));
  } catch {
    /* ignore */
  }
  return clamped;
}
