import React from 'react';
import type { SearchItem } from '../types';

export function resolvePanType(item: Pick<SearchItem, 'pan_type' | 'url'>): '115' | 'quark' {
  const t = (item.pan_type || '').toLowerCase();
  if (t === '115') return '115';
  if (/115\.com|115cdn\.com|anxia\.com/i.test(item.url || '')) return '115';
  return 'quark';
}

export const PanTypeBadge: React.FC<{
  item: Pick<SearchItem, 'pan_type' | 'url'>;
  compact?: boolean;
}> = ({ item, compact }) => {
  const is115 = resolvePanType(item) === '115';
  return (
    <span
      className={`inline-flex items-center rounded-md font-medium shrink-0 ${
        compact ? 'px-1.5 py-0.5 text-[10.5px]' : 'px-2 py-0.5 text-[11px]'
      } ${
        is115
          ? 'bg-orange-500/12 text-orange-600 dark:text-orange-400'
          : 'bg-[#2563EB]/12 text-[#2563EB] dark:text-[#60A5FA]'
      }`}
    >
      {is115 ? '115' : '夸克'}
    </span>
  );
};
