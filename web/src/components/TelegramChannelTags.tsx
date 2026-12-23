import React, { useState } from 'react';
import { Plus, X } from 'lucide-react';
import { MacButton, MacSwitch } from './MacControls';

export interface TelegramChannelTag {
  name: string;
  enabled: boolean;
}

interface TelegramChannelTagsProps {
  channels: TelegramChannelTag[];
  onChange: (next: TelegramChannelTag[]) => void;
  onNotify: (msg: string, tone?: 'info' | 'error') => void;
}

function parseChannelInput(raw: string): string | null {
  let s = raw.trim();
  s = s.replace(/^https?:\/\//i, '').replace(/^www\./i, '');
  s = s.replace(/^t\.me\//i, '').replace(/^telegram\.me\//i, '').replace(/^telegram\.dog\//i, '');
  s = s.replace(/^s\//, '').replace(/^@/, '');
  s = s.split(/[/?#]/)[0]?.trim() ?? '';
  if (!/^[A-Za-z][A-Za-z0-9_]{4,31}$/.test(s)) return null;
  return s.toLowerCase();
}

export const TelegramChannelTags: React.FC<TelegramChannelTagsProps> = ({
  channels,
  onChange,
  onNotify,
}) => {
  const [draft, setDraft] = useState('');
  const enabledCount = channels.filter((c) => c.enabled).length;

  const add = () => {
    const name = parseChannelInput(draft);
    if (!name) {
      onNotify('频道名无效，请填写 t.me/用户名 或 5–32 位用户名', 'error');
      return;
    }
    const existing = channels.find((c) => c.name === name);
    if (existing) {
      if (!existing.enabled) {
        onChange(channels.map((c) => (c.name === name ? { ...c, enabled: true } : c)));
      }
      setDraft('');
      return;
    }
    onChange([...channels, { name, enabled: true }]);
    setDraft('');
  };

  return (
    <div className="sm:col-span-3 space-y-2.5">
      <label className="text-[11px] text-[var(--text-tertiary)] block">
        Telegram 频道（已启用 {enabledCount} / {channels.length}，保存后立即用于搜片）
      </label>
      <div className="flex flex-wrap gap-2.5 min-h-[2.75rem] rounded-2xl border border-[var(--border-hairline)] p-3 overflow-visible">
        {channels.length === 0 && (
          <span className="text-[12px] text-[var(--text-tertiary)] px-2 py-1.5">还没有频道，在下方添加</span>
        )}
        {channels.map((ch) => (
          <div
            key={ch.name}
            className={`relative group inline-flex items-center gap-2 rounded-lg pl-2.5 pr-2 py-1.5 border ${
              ch.enabled
                ? 'bg-[#2563EB]/10 border-[#2563EB]/20'
                : 'bg-transparent border-[var(--border-hairline)]'
            }`}
          >
            <span className={`text-[12.5px] font-medium ${ch.enabled ? '' : 'opacity-70'}`}>{ch.name}</span>
            <span className={ch.enabled ? '' : 'opacity-70'}>
              <MacSwitch
                checked={ch.enabled}
                onChange={(on) =>
                  onChange(channels.map((item) => (item.name === ch.name ? { ...item, enabled: on } : item)))
                }
              />
            </span>
            <button
              type="button"
              aria-label={`移除 ${ch.name}`}
              onClick={() => onChange(channels.filter((item) => item.name !== ch.name))}
              className="absolute -top-1.5 -right-1.5 z-10 size-[18px] rounded-full bg-[var(--surface-elevated)] border border-[var(--border-hairline)] text-[var(--text-tertiary)] inline-flex items-center justify-center opacity-0 pointer-events-none shadow-sm transition-opacity group-hover:opacity-100 group-hover:pointer-events-auto focus-visible:opacity-100 focus-visible:pointer-events-auto hover:text-[var(--text-primary)] hover:bg-[var(--surface-subtle-hover)]"
            >
              <X className="w-2.5 h-2.5" />
            </button>
          </div>
        ))}
      </div>
      <div className="flex flex-col sm:flex-row gap-2">
        <input
          type="text"
          value={draft}
          onChange={(e) => setDraft(e.target.value)}
          onKeyDown={(e) => {
            if (e.key === 'Enter') {
              e.preventDefault();
              add();
            }
          }}
          placeholder="添加频道，例如 tgsearchers7 或 https://t.me/s/xxx"
          className="flex-1 subtle-chip rounded-xl px-3 py-2 text-[13px] outline-none"
        />
        <MacButton type="button" size="sm" onClick={add} className="self-start">
          <Plus className="w-3.5 h-3.5" />
          添加
        </MacButton>
      </div>
      <p className="text-[11px] text-[var(--text-tertiary)]">
        关掉的频道仍留在列表里，只是搜片不会去查。点 × 才从名单移除。
      </p>
    </div>
  );
};
