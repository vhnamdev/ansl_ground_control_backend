# Vendored from multi_agent_ugv/ugv_ws/src/ugv_coordinator/ugv_coordinator/scope_policy.py, copied 2026-11-30.
# Modifications: none to logic; only the package name in the (relative) imports is unchanged. No ROS dependency.
"""Offline scope clarification policy; returns proposals only and has no robot transport."""
import copy
from dataclasses import dataclass
from .scope_rules import agreement
from .scope_rules import extract

DIRECTIONS = {
    'en': {'forward':'go forward','backward':'go backward','reverse':'reverse','left':'turn left','right':'turn right','faster':'increase speed','slower':'reduce speed'},
    'vi': {'forward':'đi thẳng','backward':'đi lùi','reverse':'lùi xe','left':'rẽ trái','right':'rẽ phải','faster':'tăng tốc','slower':'giảm tốc'},
    'ko': {'forward':'앞으로 이동','backward':'뒤로 이동','reverse':'후진','left':'좌회전','right':'우회전','faster':'속도 증가','slower':'속도 감소'},
}


def describe(call, lang):
    words = DIRECTIONS.get(lang, DIRECTIONS['en'])
    value = words.get(call.get('direction'), call.get('direction', ''))
    params = ', '.join(f'{key}={call[key]}' for key in ('speed_mps','distance_m','duration_s') if key in call)
    return value + (f' ({params})' if params else '')



def clarification(reason, lang):
    return dict(kind='clarify', reason=reason, prompt={
        'vi':'Tôi chưa rõ lệnh cần thực hiện. Bạn hãy nói lại một lệnh cụ thể.',
        'ko':'명령이 명확하지 않습니다. 원하는 명령을 구체적으로 다시 말해 주세요.',
    }.get(lang, 'I am not sure which action you want. Please restate one specific command.'))


def decide(text, lang, spans, nlu, high, low):
    """Use unchanged full-sentence Stop, then scope structure, score and leaf NLU validation."""
    _, (outcome, value) = nlu.interpret(text, lang)
    if outcome == 'call' and value.get('tool') == 'stop':
        return dict(kind='stop', proposal=value, reason='baseline_stop')
    if outcome == 'yes' or (outcome == 'no' and not any(s['role'] == 'selected' for s in spans)):
        return dict(kind=outcome, reason='reply')
    selected = [s for s in spans if s['role'] == 'selected']
    if any(s['role'] in ('quoted', 'uncertain') for s in spans):
        return clarification('quoted_or_uncertain', lang)
    if len(selected) != 1:
        return clarification('missing_selected' if not selected else 'multiple_selected', lang)
    selected = selected[0]
    if selected['confidence'] < low:
        return clarification('below_low', lang)
    _, (leaf_outcome, call) = nlu.interpret(selected['text'], lang)
    if leaf_outcome != 'call' or call.get('tool') != 'drive':
        return clarification('leaf_not_valid_drive', lang)
    if agreement(call, spans, extract(text, lang)) is None:
        return clarification('rule_disagreement', lang)
    rejected = []
    for span in spans:
        if span['role'] == 'negated':
            _, (rejected_outcome, rejected_call) = nlu.interpret(span['text'], lang)
            if rejected_outcome == 'call' and rejected_call.get('tool') == 'drive':
                rejected.append(describe(rejected_call, lang))
    candidate = describe(call, lang)
    contrast = ', '.join(rejected)
    if lang == 'vi':
        prompt = f'Bạn muốn {candidate}' + (f' thay vì {contrast}' if contrast else '') + ' đúng không?'
    elif lang == 'ko':
        prompt = (f'{contrast} 대신 ' if contrast else '') + f'{candidate} 하라는 뜻인가요?'
    else:
        prompt = f'Do you mean {candidate}' + (f' instead of {contrast}' if contrast else '') + '?'
    return dict(kind='confirm' if selected['confidence'] >= high else 'clarify_candidate',
                reason='high' if selected['confidence'] >= high else 'medium',
                proposal=copy.deepcopy(call), prompt=prompt, confidence=selected['confidence'])


@dataclass
class Dialogue:
    """Bind Yes to one unexpired proposal; No, Stop or another utterance clears the old proposal."""
    high: float
    low: float
    ttl: float = 30.
    pending: object = None

    def __post_init__(self):
        if not 0 <= self.low <= self.high <= 1 or self.ttl <= 0:
            raise ValueError('require 0 <= low <= high <= 1 and positive ttl')

    def handle(self, text, lang, spans, nlu, now):
        result = decide(text, lang, spans, nlu, self.high, self.low)
        old = self.pending
        self.pending = None
        if result['kind'] == 'yes':
            if old is not None and 0 <= now - old['created'] < self.ttl:
                return dict(kind='confirmed_proposal', proposal=copy.deepcopy(old['proposal']))
            return clarification('no_pending_or_expired', lang)
        if result['kind'] == 'no':
            return dict(kind='clarify', reason='rejected', prompt={
                'vi':'Đã bỏ đề xuất. Bạn hãy nói lại lệnh muốn thực hiện.',
                'ko':'제안을 취소했습니다. 원하는 명령을 다시 말해 주세요.',
            }.get(lang, 'Proposal cancelled. Please say the corrected command.'))
        if result['kind'] in ('confirm', 'clarify_candidate'):
            self.pending = dict(created=now, proposal=copy.deepcopy(result['proposal']))
        return result
