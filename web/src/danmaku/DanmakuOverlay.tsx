import { useEffect, useRef } from 'react';
import type { DanmakuComment } from '../types';
import { colorToCss } from './useDanmaku';
import { DEFAULT_DANMAKU_STYLE, DANMAKU_DENSITIES, type DanmakuStylePrefs } from './style';

interface DanmakuOverlayProps {
  comments: DanmakuComment[];
  currentTime: number;
  paused: boolean;
  enabled: boolean;
  style?: DanmakuStylePrefs;
  opacity?: number;
  openingNotice?: string;
  episodeKey?: string;
}

interface LiveItem {
  text: string;
  color: string;
  mode: 'scroll' | 'top' | 'bottom';
  x: number;
  y: number;
  w: number;
  baseSpeed: number;
  remaining: number;
}

function modeOf(n: number): LiveItem['mode'] {
  if (n === 4) return 'bottom';
  if (n === 5) return 'top';
  return 'scroll';
}

function laneBlocked(
  items: LiveItem[],
  candidate: number,
  rowH: number,
  mode: LiveItem['mode'],
  w: number,
  baseSpeed: number,
): boolean {
  return items.some(it => {
    if (Math.abs(it.y - candidate) >= rowH) return false;
    if (mode !== 'scroll' || it.mode !== 'scroll') return true;
    const gap = w + 8 - (it.x + it.w);
    const remaining = Math.max(0, it.x + it.w + 20);
    return gap < 16 || (baseSpeed > it.baseSpeed && gap - (baseSpeed - it.baseSpeed) * remaining / it.baseSpeed < 16);
  });
}

function occupiedScrollRows(items: LiveItem[], rowCount: number, rowH: number): number[] {
  const rows: number[] = [];
  for (let row = 0; row < rowCount; row++) {
    const y = 8 + row * rowH;
    if (items.some(it => it.mode === 'scroll' && Math.abs(it.y - y) < rowH)) rows.push(row);
  }
  return rows;
}

function minDistToOccupied(row: number, occupied: number[]): number {
  let dist = Number.POSITIVE_INFINITY;
  for (const other of occupied) dist = Math.min(dist, Math.abs(row - other));
  return dist;
}

function laneEntryGap(items: LiveItem[], candidate: number, rowH: number, w: number): number {
  let gap = Number.POSITIVE_INFINITY;
  let any = false;
  for (const it of items) {
    if (Math.abs(it.y - candidate) >= rowH) continue;
    any = true;
    gap = Math.min(gap, w + 8 - (it.x + it.w));
  }
  return any ? gap : Number.POSITIVE_INFINITY;
}

/** Spread scrolling comments: farthest empty lane, otherwise the lane with the largest entry gap. */
function pickScrollRow(
  items: LiveItem[],
  rowCount: number,
  rowH: number,
  w: number,
  baseSpeed: number,
  noticeActive: boolean,
): number | undefined {
  const occupied = occupiedScrollRows(items, rowCount, rowH);
  const emptyFree: number[] = [];
  const busyFree: number[] = [];
  for (let row = 0; row < rowCount; row++) {
    const candidate = 8 + row * rowH;
    if (noticeActive && Math.abs(candidate - 8) < rowH) continue;
    if (laneBlocked(items, candidate, rowH, 'scroll', w, baseSpeed)) continue;
    if (occupied.includes(row)) busyFree.push(row);
    else emptyFree.push(row);
  }
  const pool = emptyFree.length ? emptyFree : busyFree;
  if (!pool.length) return undefined;
  const center = (rowCount - 1) / 2;
  if (emptyFree.length) {
    let best = pool[0];
    let bestScore = Number.NEGATIVE_INFINITY;
    for (const row of pool) {
      const dist = occupied.length ? minDistToOccupied(row, occupied) : 0;
      const score = occupied.length ? dist * 1000 - Math.abs(row - center) : -Math.abs(row - center);
      if (score > bestScore) {
        bestScore = score;
        best = row;
      }
    }
    return best;
  }
  let best = pool[0];
  let bestGap = Number.NEGATIVE_INFINITY;
  for (const row of pool) {
    const gap = laneEntryGap(items, 8 + row * rowH, rowH, w);
    if (gap > bestGap) {
      bestGap = gap;
      best = row;
    }
  }
  return best;
}

export function DanmakuOverlay({
  comments,
  currentTime,
  paused,
  enabled,
  style,
  opacity,
  openingNotice,
  episodeKey,
}: DanmakuOverlayProps) {
  const canvasRef = useRef<HTMLCanvasElement | null>(null);
  const itemsRef = useRef<LiveItem[]>([]);
  const lastTimeRef = useRef(currentTime);
  const cursorRef = useRef(0);
  const sortedRef = useRef<DanmakuComment[]>([]);
  const resetRef = useRef(true);
  const noticeRef = useRef<{ text: string; x: number | null; w: number } | null>(null);
  const noticeIssuedRef = useRef(false);
  const timeRef = useRef(currentTime);
  const pausedRef = useRef(paused);
  const enabledRef = useRef(enabled);
  const styleRef = useRef<DanmakuStylePrefs>({
    ...DEFAULT_DANMAKU_STYLE,
    ...(style || {}),
    opacity: opacity ?? style?.opacity ?? DEFAULT_DANMAKU_STYLE.opacity,
  });

  timeRef.current = currentTime;
  pausedRef.current = paused;
  enabledRef.current = enabled;
  styleRef.current = {
    ...DEFAULT_DANMAKU_STYLE,
    ...(style || {}),
    opacity: opacity ?? style?.opacity ?? DEFAULT_DANMAKU_STYLE.opacity,
  };

  useEffect(() => {
    noticeRef.current = null;
    noticeIssuedRef.current = false;
  }, [episodeKey]);

  useEffect(() => {
    if (openingNotice && !noticeIssuedRef.current) {
      noticeRef.current = { text: openingNotice, x: null, w: 0 };
    } else if (!openingNotice && !noticeIssuedRef.current) {
      noticeRef.current = null;
    }
  }, [openingNotice, episodeKey]);

  useEffect(() => {
    sortedRef.current = [...comments].sort((a, b) => a.time - b.time);
    resetRef.current = true;
  }, [comments]);

  useEffect(() => {
    const canvas = canvasRef.current;
    if (!canvas) return;
    const ctx = canvas.getContext('2d');
    if (!ctx) return;
    let raf = 0;
    let lastTs = performance.now();
    let nextSpawnMs = 0;
    const recent = new Map<string, number>();
    let layout = '';
    let wasEnabled = false;

    const resize = () => {
      const parent = canvas.parentElement;
      const w = parent?.clientWidth || window.innerWidth;
      const h = parent?.clientHeight || window.innerHeight;
      const dpr = Math.min(window.devicePixelRatio || 1, 2);
      canvas.width = Math.max(1, Math.floor(w * dpr));
      canvas.height = Math.max(1, Math.floor(h * dpr));
      canvas.style.width = `${w}px`;
      canvas.style.height = `${h}px`;
      ctx.setTransform(dpr, 0, 0, dpr, 0, 0);
      resetRef.current = true;
    };
    resize();
    const ro = new ResizeObserver(resize);
    if (canvas.parentElement) ro.observe(canvas.parentElement);

    const reset = (nowSec: number) => {
      const list = sortedRef.current;
      let lo = 0, hi = list.length;
      while (lo < hi) {
        const mid = (lo + hi) >>> 1;
        if (list[mid].time < nowSec - 0.15) lo = mid + 1;
        else hi = mid;
      }
      cursorRef.current = lo;
      itemsRef.current = [];
      nextSpawnMs = 0;
      recent.clear();
      lastTimeRef.current = nowSec;
      resetRef.current = false;
    };

    const spawn = (nowSec: number, ts: number) => {
      const list = sortedRef.current;
      const w = canvas.clientWidth;
      const h = canvas.clientHeight;
      const st = styleRef.current;
      const preset = DANMAKU_DENSITIES[st.density] ?? DANMAKU_DENSITIES[1];
      const fontPx = Math.max(12, 20 * st.fontScale);
      const rowH = fontPx + 8;
      const rows = Math.max(0, Math.floor((h * st.area - 8) / rowH));
      const allRows = Math.max(0, Math.floor((h - 16) / rowH));
      const interval = Number.isFinite(preset.rate) ? Math.max(1000 / preset.rate, 7500 / preset.max) : 50;
      while (cursorRef.current < list.length && list[cursorRef.current].time < nowSec - 1.5) cursorRef.current++;
      if (ts < nextSpawnMs || itemsRef.current.length >= preset.max) return;
      for (const [key, time] of recent) if (time < nowSec - 3) recent.delete(key);
      ctx.font = `bold ${fontPx}px "PingFang SC","Microsoft YaHei",sans-serif`;
      let attempts = 0;
      while (cursorRef.current < list.length && list[cursorRef.current].time <= nowSec && attempts++ < 64) {
        const c = list[cursorRef.current];
        if (!c.text.trim()) { cursorRef.current++; continue; }
        const key = c.text.trim().replace(/\s+/g, ' ');
        if (recent.has(key)) { cursorRef.current++; continue; }
        const textW = Math.ceil(ctx.measureText(c.text).width) + 8;
        const mode = modeOf(c.mode);
        const baseSpeed = Math.max(30, w / 7);
        const rowCount = mode === 'scroll' ? rows : Math.min(4, allRows);
        let y: number | undefined;
        if (mode === 'scroll') {
          const row = pickScrollRow(itemsRef.current, rowCount, rowH, w, baseSpeed, Boolean(noticeRef.current));
          if (row !== undefined) y = 8 + row * rowH;
        } else {
          for (let row = 0; row < rowCount; row++) {
            const candidate = mode === 'bottom' ? h - 8 - (row + 1) * rowH : 8 + row * rowH;
            if (noticeRef.current && Math.abs(candidate - 8) < rowH) continue;
            if (!laneBlocked(itemsRef.current, candidate, rowH, mode, w, baseSpeed)) {
              y = candidate;
              break;
            }
          }
        }
        if (rowCount === 0) { cursorRef.current++; continue; }
        if (y === undefined) return;
        cursorRef.current++;
        itemsRef.current.push({text:c.text, color:colorToCss(c.color), mode,
          x:mode === 'scroll' ? w + 8 : (w - textW) / 2, y, w:textW, baseSpeed, remaining:4.2});
        nextSpawnMs = ts + interval;
        recent.set(key, nowSec);
        return;
      }
    };

    const loop = (ts: number) => {
      const dt = Math.min(0.05, (ts - lastTs) / 1000);
      lastTs = ts;
      const w = canvas.clientWidth;
      const h = canvas.clientHeight;
      ctx.clearRect(0, 0, w, h);
      const nowSec = timeRef.current;
      const st = styleRef.current;
      const layoutKey = [w,h,st.fontScale,st.area,st.density].join(':');
      if (resetRef.current || layout !== layoutKey || wasEnabled !== enabledRef.current ||
          nowSec + 0.08 < lastTimeRef.current || nowSec - lastTimeRef.current > 1.5) {
        reset(nowSec);
        layout = layoutKey;
        wasEnabled = enabledRef.current;
      }
      if (!enabledRef.current) {
        if (noticeIssuedRef.current) noticeRef.current = null;
        lastTimeRef.current = nowSec;
        raf = requestAnimationFrame(loop);
        return;
      }
      const fontPx = Math.max(12, 20 * st.fontScale);
      if (!pausedRef.current) {
        itemsRef.current = itemsRef.current.filter(it => {
          if (it.mode === 'scroll') {
            it.x -= it.baseSpeed * st.speed * dt;
            return it.x + it.w > -20;
          }
          it.remaining -= dt;
          return it.remaining > 0;
        });
        const notice = noticeRef.current;
        if (notice) {
          ctx.font = `bold ${fontPx}px "PingFang SC","Microsoft YaHei",sans-serif`;
          notice.w = Math.ceil(ctx.measureText(notice.text).width) + 8;
          if (notice.x === null) notice.x = w;
          noticeIssuedRef.current = true;
          notice.x -= (w + notice.w) / 7 * dt;
          if (notice.x + notice.w < 0) noticeRef.current = null;
        }
        const activeNotice = noticeRef.current;
        if (!activeNotice || (activeNotice.x !== null && activeNotice.x < w - 12)) {
          spawn(nowSec, ts);
        } else {
          const list = sortedRef.current;
          while (cursorRef.current < list.length && list[cursorRef.current].time <= nowSec) cursorRef.current++;
        }
      }
      lastTimeRef.current = nowSec;
      ctx.globalAlpha = st.opacity;
      ctx.font = `bold ${fontPx}px "PingFang SC","Microsoft YaHei",sans-serif`;
      ctx.textBaseline = 'top';
      for (const it of itemsRef.current) {
        ctx.lineWidth = Math.max(2, fontPx * 0.12);
        ctx.strokeStyle = 'rgba(0,0,0,0.65)';
        ctx.fillStyle = it.color;
        ctx.strokeText(it.text, it.x, it.y);
        ctx.fillText(it.text, it.x, it.y);
      }
      const notice = noticeRef.current;
      if (notice && notice.x !== null) {
        ctx.globalAlpha = 1;
        ctx.lineWidth = Math.max(2, fontPx * 0.12);
        ctx.strokeStyle = 'rgba(0,0,0,0.8)';
        ctx.fillStyle = '#ffdd70';
        ctx.strokeText(notice.text, notice.x, 8);
        ctx.fillText(notice.text, notice.x, 8);
      }
      ctx.globalAlpha = 1;
      raf = requestAnimationFrame(loop);
    };
    raf = requestAnimationFrame(loop);
    return () => {
      cancelAnimationFrame(raf);
      ro.disconnect();
    };
  }, []);

  return (
    <canvas
      ref={canvasRef}
      className="absolute inset-0 w-full h-full pointer-events-none z-[8]"
      aria-hidden
    />
  );
}
