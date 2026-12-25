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

export function DanmakuOverlay({
  comments,
  currentTime,
  paused,
  enabled,
  style,
  opacity,
}: DanmakuOverlayProps) {
  const canvasRef = useRef<HTMLCanvasElement | null>(null);
  const itemsRef = useRef<LiveItem[]>([]);
  const lastTimeRef = useRef(currentTime);
  const cursorRef = useRef(0);
  const sortedRef = useRef<DanmakuComment[]>([]);
  const resetRef = useRef(true);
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
    let accepted: number[] = [];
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
      accepted = [];
      recent.clear();
      lastTimeRef.current = nowSec;
      resetRef.current = false;
    };

    const spawn = (nowSec: number, lastSec: number, ts: number) => {
      const list = sortedRef.current;
      const w = canvas.clientWidth;
      const h = canvas.clientHeight;
      const st = styleRef.current;
      const preset = DANMAKU_DENSITIES[st.density] ?? DANMAKU_DENSITIES[1];
      const fontPx = Math.max(12, 20 * st.fontScale);
      const rowH = fontPx + 8;
      const rows = Math.max(0, Math.floor((h * st.area - 8) / rowH));
      const allRows = Math.max(0, Math.floor((h - 16) / rowH));
      accepted = accepted.filter(t => t > ts - 1000);
      for (const [key, time] of recent) if (time < nowSec - 3) recent.delete(key);
      ctx.font = `bold ${fontPx}px "PingFang SC","Microsoft YaHei",sans-serif`;
      while (cursorRef.current < list.length && list[cursorRef.current].time <= nowSec) {
        const c = list[cursorRef.current++];
        if (c.time < lastSec - 0.15 || itemsRef.current.length >= preset.max || accepted.length >= preset.rate) continue;
        const key = c.text.trim().replace(/\s+/g, ' ');
        if (recent.has(key)) continue;
        const textW = Math.ceil(ctx.measureText(c.text).width) + 8;
        const mode = modeOf(c.mode);
        const baseSpeed = 90 + Math.min(140, textW * 0.12);
        const rowCount = mode === 'scroll' ? rows : Math.min(4, allRows);
        let y: number | undefined;
        for (let row = 0; row < rowCount; row++) {
          const candidate = mode === 'bottom' ? h - 8 - (row + 1) * rowH : 8 + row * rowH;
          const blocked = itemsRef.current.some(it => {
            if (Math.abs(it.y - candidate) >= rowH) return false;
            if (mode !== 'scroll' || it.mode !== 'scroll') return true;
            const gap = w + 8 - (it.x + it.w);
            const remaining = Math.max(0, it.x + it.w + 20);
            return gap < 16 || (baseSpeed > it.baseSpeed && gap - (baseSpeed - it.baseSpeed) * remaining / it.baseSpeed < 16);
          });
          if (!blocked) { y = candidate; break; }
        }
        if (y === undefined) continue;
        itemsRef.current.push({text:c.text, color:colorToCss(c.color), mode,
          x:mode === 'scroll' ? w + 8 : (w - textW) / 2, y, w:textW, baseSpeed, remaining:4.2});
        if (Number.isFinite(preset.rate)) accepted.push(ts);
        recent.set(key, nowSec);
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
        spawn(nowSec, lastTimeRef.current, ts);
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
