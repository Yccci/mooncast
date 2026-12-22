import { useEffect, useRef } from 'react';
import type { DanmakuComment } from '../types';
import { colorToCss } from './useDanmaku';

interface DanmakuOverlayProps {
  comments: DanmakuComment[];
  currentTime: number;
  paused: boolean;
  enabled: boolean;
  opacity: number;
}

interface LiveItem {
  text: string;
  color: string;
  mode: 'scroll' | 'top' | 'bottom';
  x: number;
  y: number;
  w: number;
  speed: number;
  born: number;
  expire: number;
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
  opacity,
}: DanmakuOverlayProps) {
  const canvasRef = useRef<HTMLCanvasElement | null>(null);
  const itemsRef = useRef<LiveItem[]>([]);
  const lastTimeRef = useRef(currentTime);
  const cursorRef = useRef(0);
  const sortedRef = useRef<DanmakuComment[]>([]);
  const timeRef = useRef(currentTime);
  const pausedRef = useRef(paused);
  const enabledRef = useRef(enabled);
  const opacityRef = useRef(opacity);

  timeRef.current = currentTime;
  pausedRef.current = paused;
  enabledRef.current = enabled;
  opacityRef.current = opacity;

  useEffect(() => {
    sortedRef.current = [...comments].sort((a, b) => a.time - b.time);
    cursorRef.current = 0;
    itemsRef.current = [];
    lastTimeRef.current = timeRef.current;
  }, [comments]);

  useEffect(() => {
    const canvas = canvasRef.current;
    if (!canvas) return;
    const ctx = canvas.getContext('2d');
    if (!ctx) return;
    let raf = 0;
    let lastTs = performance.now();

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
    };
    resize();
    const ro = new ResizeObserver(resize);
    if (canvas.parentElement) ro.observe(canvas.parentElement);

    const spawn = (nowSec: number, lastSec: number) => {
      const list = sortedRef.current;
      if (!list.length) return;
      if (nowSec + 0.05 < lastSec) {
        cursorRef.current = 0;
        itemsRef.current = [];
      }
      const w = canvas.clientWidth;
      const h = canvas.clientHeight;
      const rowH = 28;
      const rows = Math.max(3, Math.floor((h * 0.72) / rowH));
      while (cursorRef.current < list.length && list[cursorRef.current].time <= nowSec) {
        const c = list[cursorRef.current++];
        if (c.time < lastSec - 0.15) continue;
        ctx.font = 'bold 20px "PingFang SC","Microsoft YaHei",sans-serif';
        const textW = Math.ceil(ctx.measureText(c.text).width) + 8;
        const mode = modeOf(c.mode);
        const row = Math.floor(Math.random() * rows);
        const item: LiveItem = {
          text: c.text,
          color: colorToCss(c.color),
          mode,
          x: w + 8,
          y: 8 + row * rowH,
          w: textW,
          speed: 90 + Math.min(140, textW * 0.12),
          born: performance.now(),
          expire: performance.now() + 4200,
        };
        if (mode === 'bottom') {
          item.y = h - 16 - ((row % Math.max(1, Math.min(4, rows))) + 1) * rowH;
          item.x = (w - textW) / 2;
        } else if (mode === 'top') {
          item.y = 10 + (row % Math.max(1, Math.min(4, rows))) * rowH;
          item.x = (w - textW) / 2;
        }
        itemsRef.current.push(item);
      }
    };

    const loop = (ts: number) => {
      const dt = Math.min(0.05, (ts - lastTs) / 1000);
      lastTs = ts;
      const w = canvas.clientWidth;
      const h = canvas.clientHeight;
      ctx.clearRect(0, 0, w, h);
      if (!enabledRef.current) {
        raf = requestAnimationFrame(loop);
        return;
      }
      const nowSec = timeRef.current;
      if (!pausedRef.current) {
        spawn(nowSec, lastTimeRef.current);
        lastTimeRef.current = nowSec;
      } else {
        lastTimeRef.current = nowSec;
      }
      ctx.globalAlpha = opacityRef.current;
      ctx.font = 'bold 20px "PingFang SC","Microsoft YaHei",sans-serif';
      ctx.textBaseline = 'top';
      const next: LiveItem[] = [];
      for (const it of itemsRef.current) {
        if (!pausedRef.current && it.mode === 'scroll') {
          it.x -= it.speed * dt;
        }
        const live = it.mode === 'scroll' ? it.x + it.w > -20 : ts < it.expire;
        if (!live) continue;
        ctx.lineWidth = 3;
        ctx.strokeStyle = 'rgba(0,0,0,0.65)';
        ctx.fillStyle = it.color;
        ctx.strokeText(it.text, it.x, it.y);
        ctx.fillText(it.text, it.x, it.y);
        next.push(it);
      }
      itemsRef.current = next;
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
