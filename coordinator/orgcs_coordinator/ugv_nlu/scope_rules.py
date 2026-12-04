# Vendored from multi_agent_ugv/ugv_ws/src/ugv_coordinator/ugv_coordinator/scope_rules.py, copied 2026-11-30.
# Modifications: none to logic; only the package name in the (relative) imports is unchanged. No ROS dependency.
"""Experimental scope extraction: only recognized complete contrast clauses are split.

Pure text scope checking; does not publish or execute actions.
"""
import re

PATTERNS = {
    'en': [(r'^do not (.+?)[,;] (?:instead,? )?(.+?)[.!]?$', 2, 1),
           (r'^(.+?), not (.+?)[.!]?$', 1, 2),
           (r'^instead of (.+?), (.+?)[.!]?$', 2, 1)],
    'vi': [(r'^đừng (.+?)[,;] (?:hãy )?(.+?)[.!]?$', 2, 1),
           (r'^(?:hãy )?(.+?), (?:đừng|không phải) (.+?)[.!]?$', 1, 2),
           (r'^thay vì (.+?), (?:hãy )?(.+?)[.!]?$', 2, 1)],
    'ko': [(r'^(.+?) 하지 말고 (.+?)[.!]?$', 2, 1),
           (r'^(.+?) 대신 (.+?)[.!]?$', 2, 1)]}


def extract(text, lang):
    """Return selected/rejected substrings only for a single unambiguous frame."""
    text = text.strip().casefold()
    if any(mark in text for mark in ('?', '"', '“', '”', ' 또는 ', ' or ', ' hay ')):
        return None
    hits = []
    for pattern, selected, rejected in PATTERNS.get(lang, ()):
        match = re.fullmatch(pattern, text)
        if match:
            a, b = match.group(selected).strip(), match.group(rejected).strip()
            if a and b:
                hits.append((a, b))
    return hits[0] if len(hits) == 1 else None


def agreement(call, spans, rule):
    """A recognized contrast must agree on both selected and rejected spans; otherwise clarify."""
    if rule is None:
        return call
    sel=[s for s in spans if s['role']=='selected']
    neg=[s for s in spans if s['role']=='negated']
    return call if len(sel)==len(neg)==1 and rule==(sel[0]['text'].casefold(),neg[0]['text'].casefold()) else None
