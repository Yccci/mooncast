import type { DanmakuStylePrefs } from './style';
import { DEFAULT_DANMAKU_STYLE, DANMAKU_DENSITIES } from './style';

interface DanmakuStylePaneProps {
  enabled: boolean;
  onEnabledChange: (next: boolean) => void;
  style: DanmakuStylePrefs;
  onStyleChange: (next: DanmakuStylePrefs) => void;
  count?: number;
  matchedLabel?: string;
}

function SliderRow({
  label,
  value,
  display,
  min,
  max,
  step,
  testId,
  onChange,
  leftHint,
  midHint,
  rightHint,
}: {
  label: string;
  value: number;
  display: string;
  min: number;
  max: number;
  step: number;
  testId: string;
  onChange: (n: number) => void;
  leftHint: string;
  midHint?: string;
  rightHint: string;
}) {
  return (
    <div className="p-2.5 rounded-xl bg-white/[0.05] border border-white/10 space-y-2">
      <div className="flex items-center justify-between text-[11.5px]">
        <span className="text-white/80 font-medium">{label}</span>
        <span className="font-mono text-[11px] text-[#60A5FA] tabular-nums">{display}</span>
      </div>
      <input
        type="range"
        min={min}
        max={max}
        step={step}
        value={value}
        data-testid={testId}
        onChange={(e) => onChange(Number(e.target.value))}
        className="w-full accent-[#0A84FF] cursor-pointer"
      />
      <div className="flex items-center justify-between text-[10px] text-white/45">
        <span>{leftHint}</span>
        {midHint ? <span>{midHint}</span> : null}
        <span>{rightHint}</span>
      </div>
    </div>
  );
}

export function DanmakuStylePane({
  enabled,
  onEnabledChange,
  style,
  onStyleChange,
  count,
  matchedLabel,
}: DanmakuStylePaneProps) {
  const patch = (partial: Partial<DanmakuStylePrefs>) => onStyleChange({ ...style, ...partial });

  return (
    <div className="p-2.5 space-y-2 overflow-y-auto overscroll-contain">
      <div className="flex items-center justify-between gap-2 px-0.5">
        <button
          type="button"
          data-testid="danmaku-enabled"
          onClick={() => onEnabledChange(!enabled)}
          className={`px-2.5 py-1 rounded-lg text-[11px] font-medium cursor-pointer ${
            enabled ? 'bg-[#0A84FF] text-white' : 'bg-white/15 text-white/75'
          }`}
        >
          {enabled ? '弹幕开' : '弹幕关'}
        </button>
        <span className="text-[11px] text-white/50 truncate">
          {matchedLabel || (typeof count === 'number' && count > 0 ? `${count} 条` : '本地样式')}
        </span>
      </div>

      <div className="p-2.5 rounded-xl bg-white/[0.05] border border-white/10 space-y-2">
        <div className="flex items-center justify-between text-[11.5px]">
          <span className="text-white/80 font-medium">弹幕密度</span>
          <span className="text-[#60A5FA]">{style.density === 4 ? '不限数量' : '同屏最多 ' + DANMAKU_DENSITIES[style.density]?.max + ' 条'}</span>
        </div>
        <div className="grid grid-cols-5 gap-1">
          {DANMAKU_DENSITIES.map((preset, density) => (
            <button key={density} type="button" data-testid={'danmaku-density-' + density}
              aria-pressed={style.density === density} onClick={() => patch({ density })}
              className={`rounded-md py-1.5 text-[11px] cursor-pointer ${style.density === density ? 'bg-[#0A84FF] text-white' : 'bg-white/10 text-white/75'}`}>{preset.label}</button>
          ))}
        </div>
      </div>
      <SliderRow
        label="字体大小"
        value={style.fontScale}
        display={`${Math.round(style.fontScale * 100)}%`}
        min={0.6}
        max={2}
        step={0.05}
        testId="danmaku-font"
        onChange={(fontScale) => patch({ fontScale })}
        leftHint="小"
        midHint="标准"
        rightHint="大"
      />
      <SliderRow
        label="显示区域"
        value={style.area}
        display={`${Math.round(style.area * 100)}%`}
        min={0.25}
        max={1}
        step={0.05}
        testId="danmaku-area"
        onChange={(area) => patch({ area })}
        leftHint="上半"
        midHint="大半"
        rightHint="全屏"
      />
      <SliderRow
        label="滚动速度"
        value={style.speed}
        display={`${style.speed.toFixed(2)}x`}
        min={0.5}
        max={2}
        step={0.05}
        testId="danmaku-speed"
        onChange={(speed) => patch({ speed })}
        leftHint="慢"
        midHint="标准"
        rightHint="快"
      />
      <SliderRow
        label="不透明度"
        value={style.opacity}
        display={`${Math.round(style.opacity * 100)}%`}
        min={0.2}
        max={1}
        step={0.05}
        testId="danmaku-opacity"
        onChange={(opacity) => patch({ opacity })}
        leftHint="淡"
        rightHint="实"
      />

      <button
        type="button"
        onClick={() => onStyleChange({ ...DEFAULT_DANMAKU_STYLE })}
        className="w-full py-1.5 rounded-lg bg-white/10 hover:bg-white/18 text-[11px] text-white/80 cursor-pointer"
      >
        恢复默认
      </button>
    </div>
  );
}
