//! Sidecar picker matching web/src/utils/subtitle.ts pickBestSubtitle.

use regex::Regex;
use std::sync::OnceLock;

#[derive(Debug, Clone, PartialEq, Eq)]
pub struct SubtitleCandidate {
    pub id: String,
    pub label: String,
    pub fid: String,
    pub share_fid: String,
}

#[derive(Debug, Clone, Default)]
pub struct PickOptions {
    pub preferred_fid: Option<String>,
    pub preferred_name: Option<String>,
    pub is_single_movie: Option<bool>,
}

const STOP_WORDS: &[&str] = &[
    "4k", "2160p", "1080p", "720p", "uhd", "hdr", "hdr10", "dv", "remux", "bluray", "blu", "ray",
    "bdrip", "webrip", "web", "dl", "proper", "repack", "x265", "x264", "h265", "h264", "hevc",
    "avc", "aac", "ac3", "dts", "truehd", "atmos", "10bit", "8bit", "mkv", "mp4", "ts", "m2ts",
];

fn stem_re() -> &'static Regex {
    static RE: OnceLock<Regex> = OnceLock::new();
    RE.get_or_init(|| Regex::new(r"\.[^.]+$").unwrap())
}

fn sxe_re() -> &'static Regex {
    static RE: OnceLock<Regex> = OnceLock::new();
    RE.get_or_init(|| Regex::new(r"(?i)s(\d{1,2})[\s._-]*e(\d{1,4})").unwrap())
}

fn ep_re() -> &'static Regex {
    static RE: OnceLock<Regex> = OnceLock::new();
    RE.get_or_init(|| {
        Regex::new(r"(?i)(?:^|[\s._\-\[\](【])(?:ep?|第)\s*0*(\d{1,4})\s*(?:集|话|回)?(?:$|[\s._\-\[\])】])")
            .unwrap()
    })
}

fn token_split_re() -> &'static Regex {
    static RE: OnceLock<Regex> = OnceLock::new();
    RE.get_or_init(|| Regex::new(r"[._\s\-【】\[\]()&+]+").unwrap())
}

pub fn file_stem(name: &str) -> String {
    stem_re().replace(name, "").trim().to_lowercase()
}

pub fn extract_episode_tag(name: &str) -> Option<(Option<u32>, u32)> {
    if let Some(caps) = sxe_re().captures(name) {
        let season = caps.get(1)?.as_str().parse().ok()?;
        let ep = caps.get(2)?.as_str().parse().ok()?;
        return Some((Some(season), ep));
    }
    let caps = ep_re().captures(name)?;
    let ep = caps.get(1)?.as_str().parse().ok()?;
    Some((None, ep))
}

pub fn subtitle_quality_score(label: &str) -> i32 {
    let low = label.to_lowercase();
    let bilingual = Regex::new(r"简英|中英|双语|特效").unwrap().is_match(label)
        || Regex::new(r"(?i)(?:^|[^a-z])(?:chs|sc|zh)[&._\-\s]*(?:eng|en)(?:[^a-z]|$)")
            .unwrap()
            .is_match(&low)
        || Regex::new(r"(?i)(?:^|[^a-z])(?:eng|en)[&._\-\s]*(?:chs|sc|zh)(?:[^a-z]|$)")
            .unwrap()
            .is_match(&low);
    let simplified = Regex::new(r"简|中字|国语").unwrap().is_match(label)
        || Regex::new(r"(?i)(?:^|[^a-z])(?:chs|sc|zh(?:-?(?:cn|hans))?)(?:[^a-z]|$)")
            .unwrap()
            .is_match(&low);
    let traditional = label.contains('繁')
        || Regex::new(r"(?i)(?:^|[^a-z])(?:cht|tc|zh(?:-?(?:tw|hk|hant))?)(?:[^a-z]|$)")
            .unwrap()
            .is_match(&low);

    let mut score = if bilingual {
        40
    } else if simplified {
        30
    } else if traditional {
        20
    } else {
        0
    };

    if Regex::new(r"(?i)\.(ass|ssa)$").unwrap().is_match(&low) {
        score += 8;
    } else if Regex::new(r"(?i)\.srt$").unwrap().is_match(&low) {
        score += 5;
    } else if Regex::new(r"(?i)\.vtt$").unwrap().is_match(&low) {
        score += 2;
    }
    score
}

pub fn pick_best_subtitle<'a>(
    subs: &'a [SubtitleCandidate],
    video_file_name: &str,
    opts: &PickOptions,
) -> Option<&'a SubtitleCandidate> {
    if subs.is_empty() {
        return None;
    }

    if let Some(preferred_fid) = opts
        .preferred_fid
        .as_deref()
        .map(str::trim)
        .filter(|s| !s.is_empty())
    {
        if let Some(hit) = subs.iter().find(|s| {
            s.id == preferred_fid
                || s.fid == preferred_fid
                || s.share_fid == preferred_fid
                || s.id == format!("cloud:{preferred_fid}")
                || s.id == format!("share-sub:{preferred_fid}")
        }) {
            return Some(hit);
        }
    }
    if let Some(preferred_name) = opts
        .preferred_name
        .as_deref()
        .map(str::trim)
        .filter(|s| !s.is_empty())
    {
        if let Some(hit) = subs.iter().find(|s| s.label == preferred_name) {
            return Some(hit);
        }
    }

    let v_stem = file_stem(video_file_name);
    if !v_stem.is_empty() {
        let stem_matches: Vec<&SubtitleCandidate> = subs
            .iter()
            .filter(|s| {
                let s_stem = file_stem(&s.label);
                !s_stem.is_empty() && (s_stem.contains(&v_stem) || v_stem.contains(&s_stem))
            })
            .collect();
        if !stem_matches.is_empty() {
            return pick_highest_quality(&stem_matches);
        }
    }

    let v_ep = extract_episode_tag(video_file_name);
    if let Some((v_season, v_ep_num)) = v_ep {
        let ep_matches: Vec<&SubtitleCandidate> = subs
            .iter()
            .filter(|s| {
                let Some((s_season, s_ep)) = extract_episode_tag(&s.label) else {
                    return false;
                };
                if s_ep != v_ep_num {
                    return false;
                }
                match (v_season, s_season) {
                    (Some(vs), Some(ss)) => vs == ss,
                    _ => true,
                }
            })
            .collect();
        if !ep_matches.is_empty() {
            return pick_highest_quality(&ep_matches);
        }
    }

    if !video_file_name.is_empty() {
        let mut best_sim = 0;
        let mut sim_matches: Vec<&SubtitleCandidate> = Vec::new();
        for s in subs {
            let sim = prefix_similarity(video_file_name, &s.label);
            if sim > best_sim {
                best_sim = sim;
                sim_matches.clear();
                sim_matches.push(s);
            } else if sim > 0 && sim == best_sim {
                sim_matches.push(s);
            }
        }
        if !sim_matches.is_empty() {
            return pick_highest_quality(&sim_matches);
        }
    }

    if opts.is_single_movie == Some(true)
        || subs.len() == 1
        || (opts.is_single_movie != Some(false) && v_ep.is_none())
    {
        let all: Vec<&SubtitleCandidate> = subs.iter().collect();
        return pick_highest_quality(&all);
    }

    None
}

pub fn matches_track(track_name: &str, candidate: &SubtitleCandidate) -> bool {
    let track = track_name.trim();
    if track.is_empty() {
        return false;
    }
    if track.eq_ignore_ascii_case(&candidate.label) {
        return true;
    }
    let track_stem = file_stem(track);
    let sub_stem = file_stem(&candidate.label);
    !track_stem.is_empty()
        && !sub_stem.is_empty()
        && (track_stem == sub_stem
            || track_stem.contains(&sub_stem)
            || sub_stem.contains(&track_stem))
}

fn pick_highest_quality<'a>(candidates: &[&'a SubtitleCandidate]) -> Option<&'a SubtitleCandidate> {
    candidates
        .iter()
        .copied()
        .max_by_key(|s| subtitle_quality_score(&s.label))
}

fn core_tokens(name: &str) -> Vec<String> {
    let raw_tokens: Vec<String> = token_split_re()
        .split(&file_stem(name))
        .map(|t| t.trim().to_string())
        .filter(|t| !t.is_empty())
        .collect();
    let mut out = Vec::new();
    for t in &raw_tokens {
        if STOP_WORDS.contains(&t.as_str()) {
            break;
        }
        out.push(t.clone());
    }
    if out.is_empty() {
        raw_tokens
    } else {
        out
    }
}

fn prefix_similarity(video_name: &str, sub_name: &str) -> i32 {
    let vt = core_tokens(video_name);
    let st = core_tokens(sub_name);
    if vt.is_empty() || st.is_empty() {
        return 0;
    }

    let mut common_prefix = 0;
    let max_prefix = vt.len().min(st.len());
    while common_prefix < max_prefix && vt[common_prefix] == st[common_prefix] {
        common_prefix += 1;
    }
    if common_prefix >= 2 {
        return (common_prefix as i32) * 10;
    }
    if common_prefix == 1 && vt.len() == 1 {
        return 10;
    }

    let v_head: Vec<&String> = vt.iter().take(6).collect();
    let s_head: std::collections::HashSet<&String> = st.iter().take(6).collect();
    let overlap = v_head.iter().filter(|t| s_head.contains(*t)).count();
    if overlap >= 2 && (overlap as f64) / (v_head.len().min(6) as f64) >= 0.5 {
        return (overlap as i32) * 6;
    }
    0
}

#[cfg(test)]
mod tests {
    use super::*;

    fn sub(fid: &str, name: &str) -> SubtitleCandidate {
        SubtitleCandidate {
            id: fid.to_string(),
            label: name.to_string(),
            fid: fid.to_string(),
            share_fid: String::new(),
        }
    }

    #[test]
    fn episode_match_prefers_bilingual_ass_over_last_sidecar() {
        let subs = vec![
            sub("1", "Show.S01E01.cht.srt"),
            sub("2", "Show.S01E02.cht.srt"),
            sub("3", "Show.S01E02.简英.ass"),
            sub("4", "Show.S01E03.chs.srt"),
        ];
        let picked = pick_best_subtitle(
            &subs,
            "Show.S01E02.1080p.mkv",
            &PickOptions {
                is_single_movie: Some(false),
                ..Default::default()
            },
        );
        assert_eq!(picked.map(|s| s.fid.as_str()), Some("3"));
    }

    #[test]
    fn unmatched_multi_episode_stays_closed() {
        let subs = vec![
            sub("1", "Show.S01E01.chs.srt"),
            sub("2", "Show.S01E03.chs.srt"),
        ];
        assert!(pick_best_subtitle(
            &subs,
            "Show.S01E02.mkv",
            &PickOptions {
                is_single_movie: Some(false),
                ..Default::default()
            },
        )
        .is_none());
    }

    #[test]
    fn remembered_fid_wins() {
        let subs = vec![
            sub("a", "Show.S01E02.cht.srt"),
            sub("b", "Show.S01E02.chs.ass"),
        ];
        let picked = pick_best_subtitle(
            &subs,
            "Show.S01E02.mkv",
            &PickOptions {
                preferred_fid: Some("a".into()),
                is_single_movie: Some(false),
                ..Default::default()
            },
        );
        assert_eq!(picked.map(|s| s.fid.as_str()), Some("a"));
    }
}
