"""Rule-based team parser (VI / EN / KO). Returns an Intent, or None when it does not understand in full."""
import re
from dataclasses import dataclass

from .model import fold, has_any, has_word, resolve_robot, ID_TOKEN  # noqa: F401

STOP_RAW = re.compile(r'(?<!\w)(stop|halt)(?!\w)|dừng|ngừng|멈춰|멈춤|멈추|정지|중지')
STOP_FOLDED = re.compile(r'\bdung (lai|het|ngay|tat ca)\b')
YES = {'yes', 'y', 'ok', 'okay', 'confirm', 'co', 'dong y', 'duoc', 'u', 'vang', 'gui di', '네', '응', '예', '좋아', '확인'}
NO = {'no', 'n', 'cancel', 'khong', 'huy', 'thoi', 'bo qua', 'khong can', '아니', '아니요', '취소', '싫어'}
RX = {k: re.compile(v) for k, v in dict(
    rescue=r'giai cuu|cuu ho|cuu nguoi|rescue|\bsar\b|구조(?!\s*대상)|구출',
    regroup=r'tap hop|tap trung|regroup|gather|rally|집결|모여',
    recall=r'thu hoi|trieu hoi|\brecall\b|call back|ve het|회수|전원 복귀|전원 귀환',
    ret=r've nha|ve diem xuat phat|quay ve|tro ve|return (to )?(home|base)|come back|go home|\brtl\b|복귀|귀환|돌아와',
    hold=r'giu nguyen|giu vi tri|dung yen|\bhold\b|hover|loiter|stay (put|here|there)|대기|제자리|호버',
    scout=r'trinh sat|\bquet\b|scout|survey|sweep|search|kham pha|tuan tra|patrol|수색|정찰|탐색',
    go=r'\b(di|chay|bay|tien|chuyen|ra)\s+(toi|den|vao)\b|\bdi chuyen\b|\b(toi|den)\s+(det|diem|vi tri|nan nhan|muc tieu|'
       r'phat hien|toa do|-?\d)|\b(toi|den)\s+cho\s+(nan nhan|nguoi|muc tieu|det)|\bsend\b.*\bto\b|\bto the (victim|person|target|detection)|보내|에게 가|\bgo to\b|\bgoto\b|move to|head to|fly to|drive to|navigate to|이동|(으로|로) ?(가|출동)|가줘|가라|출동',
    listdet=r'danh sach|\bdetections?\b|phat hien|nan nhan|victims?|\bfound\b|탐지|발견',
    status=r'trang thai|tinh hinh|status|report|bao cao|상태|보고|(how|where) (is|are) (the |my )?(team|robots?|uav|ugv|drone|quadruped|they)|dang (lam gi|o dau)',
).items()}
ALL_RX = re.compile(r'\b(tat ca|moi|het|all|everyone|every)\b|전체|전원|모두')
COORD = re.compile(r'(-?\d+(?:\.\d+)?)\s*[,;]\s*(-?\d+(?:\.\d+)?)')
LABEL_WORDS = {'person': ('nguoi', 'nan nhan', 'person', 'victim', 'people', '사람', '피해자', '구조 대상', '대상'),
               'car': ('car', 'xe', 'vehicle', '자동차', '차')}
PERSON_LABELS = ('person', 'victim', 'human', 'people', 'casualty')
GENERIC = ('it', 'no', 'do', 'doi tuong', 'target', 'detection', 'phat hien', 'muc tieu', '목표', '탐지', '그곳')


LOOSE = ('send', 'move', 'fly', 'robot', 'robots', 'drone', 'uav', 'ugv', 'team', 'xe', 'doi', 'bay', 'gui', 'scout', 'hold',
         'return', 'status', 'giu', 'tiep', 'trinh', '이동', '로봇', '드론', '팀')


def looks_like_command(text, ctx):
    """Command-like but not understood -> clarify; anything else is chat -> refuse."""
    f = fold(text)
    return (resolve_robot(text, ctx)[0] != 'none' or bool(COORD.search(text)) or has_any(f, LOOSE)
            or any(has_word(f, str(d['id']).lower()) for d in ctx.detections))


@dataclass
class Intent:
    name: str                 # tool or skill name, or 'yes' / 'no'
    kind: str = 'tool'        # tool | skill | yes | no
    robot_text: str = ''
    target_text: str = ''
    detection_id: str = ''    # explicit detection named for rescue


def is_stop(text):
    low = text.lower()
    return bool(STOP_RAW.search(low) or STOP_FOLDED.search(fold(text)))


def resolve_target(text, ctx):
    """-> ('ok', 'detection:<id>' | 'point:<lat>,<lon>') | ('none', None) | ('ambiguous', [ids])."""
    f = fold(text)
    ids = [str(d['id']) for d in ctx.detections]
    named = [i for i in ids if has_word(f, i.lower())]
    if named:
        return 'ok', f'detection:{named[0]}'
    m = COORD.search(text)
    if m:
        return 'ok', f'point:{float(m.group(1))},{float(m.group(2))}'
    if not ctx.detections:
        return 'none', None
    hits = [d for d in ctx.detections for lab, words in LABEL_WORDS.items()
            if has_any(f, words) and str(d.get('label', '')).lower() == lab]
    if not hits and has_any(f, LABEL_WORDS['person']):         # 'victim' etc.: a person word means the rescue targets
        pl = [d for d in ctx.detections if str(d.get('label', '')).lower() in PERSON_LABELS]
        hits = pl or ctx.detections
    hits = list({str(d['id']): d for d in hits}.values())
    if not hits and has_any(f, GENERIC):
        hits = ctx.detections
    if len(hits) == 1:
        return 'ok', f'detection:{hits[0]["id"]}'
    return ('ambiguous', [str(d['id']) for d in hits]) if hits else ('none', None)


def parse(text, ctx):
    f = ' '.join(fold(text).split())
    bare = re.sub(r'[\s.!?~]+', ' ', f).strip()
    if bare in YES:
        return Intent('yes', 'yes')
    if bare in NO:
        return Intent('no', 'no')
    skill = lambda n, **kw: Intent(n, 'skill', text, text, **kw)    # noqa: E731
    tool = lambda n: Intent(n, 'tool', text, text)                  # noqa: E731
    if RX['rescue'].search(f):
        named = next((str(d['id']) for d in ctx.detections if has_word(f, str(d['id']).lower())), '')
        return skill('rescue', detection_id=named)
    if RX['regroup'].search(f):
        return skill('regroup')
    if RX['recall'].search(f) or (RX['ret'].search(f) and ALL_RX.search(f)):
        return skill('recall')
    if RX['ret'].search(f):
        return tool('return_home')
    if RX['hold'].search(f):
        return tool('hold')
    go_target = RX['go'].search(f) and resolve_target(text, ctx)[0] != 'none'
    if go_target:
        return tool('go_to')
    if RX['scout'].search(f):
        return tool('scout_area')
    if RX['go'].search(f):
        return tool('go_to')
    if RX['listdet'].search(f):
        return tool('list_detections')
    if RX['status'].search(f):
        return tool('status')
    return None


NEGATION = re.compile(r"\b(dung|khong|don't|dont|do not|never|not|no need|without)\b|말고|지 ?마\b|마세요|않")
ACT_KEYS = ('rescue', 'regroup', 'recall', 'ret', 'hold', 'scout', 'go')


def sure(text, intent):
    """The rules only act alone when the sentence is plainly one command: no negation, no 'then' chain, one act.
    Otherwise the team NLU decides (rules still answer when no NLU model is loaded)."""
    from .nlu_assemble import LINK
    f = ' '.join(fold(text).split())
    if NEGATION.search(f) or LINK.search(' ' + f + ' '):
        return False
    hits = {k for k in ACT_KEYS if RX[k].search(f)}
    if 'recall' in hits:
        hits -= {'ret'}
    return len(hits) <= 1
