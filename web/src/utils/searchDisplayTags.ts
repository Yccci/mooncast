import type { SearchItem } from '../types';

// Presentation only. Keep original tags and episode_count for ranking.
const episodeTag = /^(?:(?:全|更(?:至)?|实|共|第)\s*\d{1,4}集|\d{1,4}[-~～]\d{1,4}集)$/;

export function searchDisplayTags(item: Pick<SearchItem, 'tags' | 'file_count'>): string[] {
  const tags = (item.tags || []).filter(tag => !episodeTag.test(tag.trim()));
  const count = item.file_count;
  return typeof count === 'number' && Number.isInteger(count) && count > 0
    ? [...tags, count + '个文件'] : tags;
}
