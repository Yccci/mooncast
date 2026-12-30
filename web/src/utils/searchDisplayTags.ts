import type { SearchItem } from '../types';

// Display the title-derived label, never the count adjusted by link validation.
const episodeTag = /^(?:(?:全|更(?:至)?|实|共|第)\s*\d{1,4}[集话期話]|\d{1,4}[-~～]\d{1,4}[集话期話]|\d+个文件)$/;

export function searchDisplayTags(item: Pick<SearchItem, 'tags' | 'episode_label'>): string[] {
  const tags = (item.tags || []).filter(tag => !episodeTag.test(tag.trim()));
  return item.episode_label ? [...tags, item.episode_label] : tags;
}
