import React, { useMemo, useState } from 'react';
import { Search } from 'lucide-react';
import { MacButton, MacSwitch } from './MacControls';

interface SearchPluginsPaneProps {
  allPlugins: string[];
  enabledPlugins: string[];
  onChange: (next: string[]) => void;
  onNotify: (msg: string, tone?: 'info' | 'error') => void;
}

const PLUGIN_LABELS: Record<string, string> = {
  '488run': '488盘',
  ahhhhfs: 'A姐分享',
  aikanzy: '爱看资源',
  aipan: '爱盼',
  ash: 'ASH',
  btbtlb: 'BT之家',
  duoduo: '多多',
  dy4k: '4K电影',
  dyyj: '电影云集',
  erxiaopan: '二小盘',
  feikuai: '飞快盘',
  haitunsou: '海豚搜',
  hunhepan: '混合盘',
  ikantv: '爱看',
  jikepan: '即刻盘',
  jutoushe: '剧头社',
  kkmao: '夸克猫',
  kpkuang: '看片狂人',
  meitizy: '美剧资源',
  melost: '影盘社',
  pansearch: '盘搜',
  panta: 'PanTa',
  panyq: '盘友圈',
  pianku: '片库',
  quark4k: '夸克4K',
  quarkres: '夸克热门',
  quarktv: '夸克TV',
  qupanshe: '趣盘社',
  qupansou: '趣盘搜',
  wanou: '玩偶哥哥',
  xiaokupan: '小酷盘',
  yingso: '影搜',
};

function pluginLabel(id: string): string {
  return PLUGIN_LABELS[id] || id;
}

export const SearchPluginsPane: React.FC<SearchPluginsPaneProps> = ({
  allPlugins,
  enabledPlugins,
  onChange,
  onNotify,
}) => {
  const [query, setQuery] = useState('');
  const enabledSet = useMemo(() => new Set(enabledPlugins), [enabledPlugins]);

  const filtered = useMemo(() => {
    const q = query.trim().toLowerCase();
    if (!q) return allPlugins;
    return allPlugins.filter((id) => {
      const label = pluginLabel(id).toLowerCase();
      return id.toLowerCase().includes(q) || label.includes(q);
    });
  }, [allPlugins, query]);

  const toggle = (id: string, on: boolean) => {
    if (on) {
      if (enabledSet.has(id)) return;
      onChange([...enabledPlugins, id].sort((a, b) => a.localeCompare(b)));
      return;
    }
    if (!enabledSet.has(id)) return;
    if (enabledPlugins.length <= 1) {
      onNotify('至少保留一个搜索插件', 'error');
      return;
    }
    onChange(enabledPlugins.filter((name) => name !== id));
  };

  const enableAll = () => onChange([...allPlugins]);
  const disableFilteredOff = () => {
    if (filtered.length === 0) return;
    const drop = new Set(filtered);
    const next = enabledPlugins.filter((name) => !drop.has(name));
    if (next.length === 0) {
      onNotify('至少保留一个搜索插件', 'error');
      return;
    }
    onChange(next);
  };

  return (
    <div className="sm:col-span-3 space-y-2.5">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <label className="text-[11px] text-[var(--text-tertiary)]">
          搜索插件（已启用 {enabledPlugins.length} / {allPlugins.length}）
        </label>
        <div className="flex items-center gap-1.5">
          <MacButton type="button" size="sm" onClick={enableAll} disabled={enabledPlugins.length === allPlugins.length}>
            全部启用
          </MacButton>
          {query.trim() !== '' && (
            <MacButton type="button" size="sm" onClick={disableFilteredOff} disabled={enabledPlugins.length <= 1}>
              关闭筛选结果
            </MacButton>
          )}
        </div>
      </div>
      <div className="relative">
        <Search className="w-3.5 h-3.5 absolute left-3 top-1/2 -translate-y-1/2 text-[var(--text-tertiary)]" />
        <input
          type="search"
          value={query}
          onChange={(e) => setQuery(e.target.value)}
          placeholder="筛选插件名，例如 海豚搜 / haitunsou"
          className="w-full subtle-chip rounded-xl pl-8 pr-3 py-2 text-[13px] outline-none"
          onKeyDown={(e) => {
            if (e.key === 'Enter') e.preventDefault();
          }}
        />
      </div>
      <div className="max-h-72 overflow-y-auto rounded-2xl border border-[var(--border-hairline)] p-2 grid grid-cols-1 sm:grid-cols-2 gap-1.5">
        {filtered.length === 0 && (
          <p className="sm:col-span-2 text-[12px] text-[var(--text-tertiary)] px-2 py-3">没有匹配的插件</p>
        )}
        {filtered.map((id) => {
          const on = enabledSet.has(id);
          return (
            <div
              key={id}
              className={`flex items-center justify-between gap-3 px-3 py-2 rounded-xl ${
                on ? 'bg-[#2563EB]/8' : 'subtle-chip'
              }`}
            >
              <div className="min-w-0">
                <div className="text-[13px] font-medium truncate">{pluginLabel(id)}</div>
                {pluginLabel(id) !== id && (
                  <div className="text-[10px] text-[var(--text-tertiary)] truncate">{id}</div>
                )}
              </div>
              <MacSwitch checked={on} onChange={(next) => toggle(id, next)} />
            </div>
          );
        })}
      </div>
      <p className="text-[11px] text-[var(--text-tertiary)]">
        关闭的插件不会参与搜片。名单为空时默认启用全部夸克可用源；磁力 / BT 源不在此列出。
      </p>
    </div>
  );
};
