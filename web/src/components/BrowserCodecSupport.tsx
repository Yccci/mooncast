import type { BrowserCodecSample } from '../utils/playbackCapabilities';

const codecLabels: Record<string, string> = {
  AVC: 'H.264',
  HEVC: 'H.265',
  AV1: 'AV1',
  VP9: 'VP9',
};

export function BrowserCodecSupport({ samples }: { samples: BrowserCodecSample[] }) {
  return (
    <div className="space-y-1.5 border-t border-white/10 pt-1.5">
      <div className="text-white/65">浏览器编码支持 <span className="text-white/40">（样例）</span></div>
      {samples.length === 0 ? (
        <div className="text-white/45">未检测</div>
      ) : (
        <div className="grid grid-cols-2 gap-x-1.5 gap-y-1">
          {samples.map(({ name, supported }) => (
            <div key={name} className="flex min-w-0 items-center justify-between gap-1 rounded-md bg-white/[0.06] px-1.5 py-1">
              <span className="whitespace-nowrap text-white/85" title={name}>{codecLabels[name] || name}</span>
              <span
                className={`shrink-0 whitespace-nowrap ${supported ? 'text-emerald-300' : 'text-white/50'}`}
                title={supported ? '浏览器报告支持该编码样例' : '浏览器未报告支持该编码样例'}
              >{supported ? '支持' : '未确认'}</span>
            </div>
          ))}
        </div>
      )}
      <div className="text-white/40 leading-relaxed">仅为样例检测，不代表实际硬解。</div>
    </div>
  );
}
