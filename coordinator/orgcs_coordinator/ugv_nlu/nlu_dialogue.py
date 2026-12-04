# Vendored from multi_agent_ugv/ugv_ws/src/ugv_coordinator/ugv_coordinator/nlu_dialogue.py, copied 2026-11-30.
# Modifications: none to logic; only the package name in the (relative) imports is unchanged. No ROS dependency.
"""Plugs the NLU into the dialogue manager (dialogue.ControlDialogue) and writes the replies from templates.

Same contract as dialogue.SemanticInterpreter: (text, state, lang, active, history, pending, cancel) ->
(result, trace) with result = {'decision', 'call', 'reply'}; but no LLM: the decision comes from the NLU model and
the reply from templates (NLG). Stop runs at once; a call below confirm_threshold becomes a confirmation question;
'yes' / 'no' only act on a pending proposal.
"""
from .dialogue import describe

TEMPLATES = {
    'refuse': {'en': 'I only take driving and mission commands for the robot.',
               'vi': 'Mình chỉ nhận lệnh lái và nhiệm vụ của xe.',
               'ko': '저는 로봇 주행과 임무 명령만 받을 수 있어요.'},
    'clarify': {'en': 'I did not understand. Please say the command again, for example "turn left" or "find the red car".',
                'vi': 'Mình chưa hiểu. Bạn nói lại lệnh giúp mình, ví dụ "rẽ trái" hoặc "tìm xe màu đỏ".',
                'ko': '잘 이해하지 못했어요. "왼쪽으로 돌아" 또는 "빨간 차 찾아"처럼 다시 말씀해 주세요.'},
    'nothing_pending': {'en': 'There is nothing waiting for confirmation.',
                        'vi': 'Hiện không có lệnh nào chờ xác nhận.',
                        'ko': '확인할 명령이 없어요.'},
    'confirmed': {'en': 'Confirmed.', 'vi': 'Đã xác nhận.', 'ko': '확인했어요.'},
    'cancelled': {'en': 'Proposal cancelled.', 'vi': 'Đã hủy đề xuất.', 'ko': '제안을 취소했어요.'},
    'stop': {'en': 'Stopping.', 'vi': 'Dừng lại.', 'ko': '정지합니다.'},
    'ack': {'en': 'OK, {action}.', 'vi': 'Được, {action}.', 'ko': '네, {action}.'},
}


def reply_text(key, lang='en', **fields):
    table = TEMPLATES[key]
    return table.get(lang, table['en']).format(**fields)


class NluInterpreter:
    def __init__(self, model, confirm_threshold=.97):
        self.model, self.confirm_threshold = model, confirm_threshold

    def __call__(self, text, state, lang, active, history, pending, cancel):
        pred, (outcome, value) = self.model.interpret(text, lang, active)
        trace = dict(original_text=text, route='nlu', outcome=outcome,
                     reason=None if outcome == 'call' else value,
                     confidence=dict(kind=pred.get('kind_p'), dir=pred.get('dir_p')))
        # Yes / no only mean something while a proposal waits for confirmation
        if outcome in ('yes', 'no'):
            if pending is None:
                return dict(decision='reject', call=None, reply=reply_text('nothing_pending', lang)), trace
            if outcome == 'yes':
                return dict(decision='confirm', call=None, reply=reply_text('confirmed', lang)), trace
            return dict(decision='cancel', call=None, reply=reply_text('cancelled', lang)), trace
        # Not a command for the robot, or not understood: answer from a template
        if outcome == 'refuse':
            return dict(decision='chat', call=None, reply=reply_text('refuse', lang)), trace
        if outcome != 'call':
            return dict(decision='clarify', call=None, reply=reply_text('clarify', lang)), trace
        # Commands: stop at once; others run directly when confident enough, otherwise ask to confirm
        if value.get('tool') == 'stop':
            return dict(decision='command', call=value, reply=reply_text('stop', lang)), trace
        conf = min(c for c in (pred.get('kind_p'), pred.get('dir_p') if value.get('tool') == 'drive' else None)
                   if c is not None)
        if conf >= self.confirm_threshold:
            return dict(decision='command', call=value, reply=reply_text('ack', lang, action=describe(value, lang))), trace
        return dict(decision='clarify', call=value, reply=''), trace          # ControlDialogue asks to confirm

    def warm(self, cancel=lambda: False):
        self.model.interpret('stop')
