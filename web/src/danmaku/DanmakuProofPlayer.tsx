import { useEffect, useMemo, useRef, useState } from 'react';
import { api } from '../api';
import { DanmakuOverlay } from './DanmakuOverlay';
import { DanmakuStylePane } from './DanmakuStylePane';
import { DEFAULT_DANMAKU_STYLE, type DanmakuStylePrefs } from './style';
import type { DanmakuLoadResult } from '../types';

const PROOF_TITLE = '庆余年';
const PROOF_FILE = '庆余年.S01E01.mkv';

export function DanmakuProofPlayer() {
  const videoRef = useRef<HTMLVideoElement | null>(null);
  const [result, setResult] = useState<DanmakuLoadResult | null>(null);
  const [err, setErr] = useState('');
  const [currentTime, setCurrentTime] = useState(0);
  const [paused, setPaused] = useState(true);
  const [ready, setReady] = useState(false);
  const [enabled, setEnabled] = useState(true);
  const [style, setStyle] = useState<DanmakuStylePrefs>({ ...DEFAULT_DANMAKU_STYLE });

  useEffect(() => {
    let cancelled = false;
    api
      .loadDanmaku({ title: PROOF_TITLE, file_name: PROOF_FILE })
      .then((res) => {
        if (!cancelled) setResult(res);
      })
      .catch((e: unknown) => {
        if (!cancelled) setErr(e instanceof Error ? e.message : '弹幕加载失败');
      });
    return () => {
      cancelled = true;
    };
  }, []);

  useEffect(() => {
    const video = videoRef.current;
    if (!video) return;
    const canvas = document.createElement('canvas');
    canvas.width = 1280;
    canvas.height = 720;
    const ctx = canvas.getContext('2d');
    if (!ctx) return;
    let frame = 0;
    let timer = 0;
    const draw = () => {
      frame += 1;
      ctx.fillStyle = '#0b1220';
      ctx.fillRect(0, 0, canvas.width, canvas.height);
      ctx.fillStyle = '#1d4ed8';
      ctx.fillRect((frame * 6) % (canvas.width + 240) - 120, 280, 240, 96);
      ctx.fillStyle = '#e2e8f0';
      ctx.font = 'bold 42px sans-serif';
      ctx.fillText(`${PROOF_TITLE}  ·  第一集`, 64, 92);
      ctx.font = '22px sans-serif';
      ctx.fillStyle = '#93c5fd';
      ctx.fillText('网页播放器弹幕层（JSON，非 ASS 字幕轨）', 64, 140);
    };
    draw();
    timer = window.setInterval(draw, 40);
    const stream = canvas.captureStream(25);
    video.srcObject = stream;
    video.play().catch(() => {});
    return () => {
      window.clearInterval(timer);
      video.srcObject = null;
    };
  }, []);

  useEffect(() => {
    if (paused) return;
    const id = window.setInterval(() => {
      setCurrentTime((t) => t + 0.05);
    }, 50);
    return () => window.clearInterval(id);
  }, [paused]);

  const comments = useMemo(() => result?.comments ?? [], [result]);
  const status = err
    ? err
    : !result
      ? '正在匹配弹幕…'
      : result.matched
        ? `已匹配 ${result.anime_title || PROOF_TITLE} ${result.episode_title || ''} · ${result.count} 条`
        : result.message || '未匹配到弹幕';

  return (
    <div className="min-h-screen bg-black text-white flex flex-col">
      <div className="px-4 py-3 flex items-center justify-between bg-black/80 border-b border-white/10">
        <div>
          <div className="text-[15px] font-semibold">{PROOF_TITLE}</div>
          <div className="text-[12px] text-white/60">{PROOF_FILE}</div>
        </div>
        <div className="text-[12px] text-sky-300" data-testid="danmaku-status">
          {status}
        </div>
      </div>
      <div className="relative flex-1 min-h-[360px] bg-black">
        <video
          ref={videoRef}
          className="absolute inset-0 w-full h-full object-cover"
          playsInline
          muted
          onPlay={() => {
            setPaused(false);
            setReady(true);
          }}
          onPause={() => setPaused(true)}
        />
        <DanmakuOverlay
          comments={comments}
          currentTime={currentTime}
          paused={paused || !ready}
          enabled={enabled}
          style={style}
        />
        <div className="absolute right-3 top-3 z-20 w-[260px] rounded-2xl border border-white/15 bg-black/82 backdrop-blur-xl shadow-2xl">
          <div className="px-3 py-2 border-b border-white/10 text-[12px] text-white/70">弹幕设置</div>
          <DanmakuStylePane
            enabled={enabled}
            onEnabledChange={setEnabled}
            style={style}
            onStyleChange={setStyle}
            count={result?.count}
            matchedLabel={result?.matched ? `${result.count} 条` : undefined}
          />
        </div>
      </div>
    </div>
  );
}
