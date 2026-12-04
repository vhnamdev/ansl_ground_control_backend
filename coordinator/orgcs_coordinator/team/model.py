"""Team data model and robot reference resolution (VI / EN / KO)."""
import re
import unicodedata
from dataclasses import dataclass, field

HANGUL = re.compile('[가-힣]')
GROUND = ('ugv', 'quadruped')
ROLE_WORDS = {'scout': ('trinh sat', 'scout', 'scouts', '정찰'),
              'supply': ('tiep te', 'supply', 'resupply', '보급'),
              'approach': ('tiep can', 'approach', '접근')}
# longest phrases first inside _words(); "cho robot" must win over a bare "robot"
TYPE_WORDS = {'quadruped': ('cho robot', 'robot 4 chan', 'robot bon chan', 'robot dog', 'quadruped', 'dog', '로봇개',
                            '로봇 개', '4족'),
              'uav': ('drone', 'uav', 'may bay', '드론', 'flycam'),
              'ugv': ('xe', 'ugv', 'car', 'rover', '무인차', '자동차', '차량')}
ALL_WORDS = ('tat ca', 'ca doi', 'toan doi', 'moi', 'het', 'all', 'everyone', 'every', 'whole team', 'the team',
             'all robots', '전체', '전원', '모두', '팀 전체')
ID_TOKEN = re.compile(r'(?<![\w-])[a-z][a-z0-9]*-\d+(?![\w-])')


def fold(text):
    """Lowercase and strip Latin diacritics (đ -> d); Hangul is kept composed so Korean keywords still match."""
    out = []
    for ch in text.lower().replace('đ', 'd'):
        out.append(ch if HANGUL.match(ch) else ''.join(c for c in unicodedata.normalize('NFD', ch)
                                                      if not unicodedata.combining(c)))
    return ''.join(out)


def has_word(folded, word):
    if HANGUL.search(word):
        return word in folded
    return re.search(r'(?<![a-z0-9])' + re.escape(word) + r'(?![a-z0-9])', folded) is not None


def has_any(folded, words):
    return any(has_word(folded, w) for w in words)


@dataclass
class Robot:
    robot_id: str
    vehicle_type: str
    role: str = ''


@dataclass
class Ctx:
    team: list
    detections: list = field(default_factory=list)   # [{'id','lat','lon','label'}]
    area: list = field(default_factory=list)         # [[lat, lon], ...]
    lang: str = 'en'

    def robot(self, rid):
        return next((r for r in self.team if r.robot_id == rid), None)


def resolve_robot(text, ctx, verb_role=None, _retry=True):
    """-> (status, [robot_id]); status: ok | all | none (no reference) | unknown | ambiguous.
    `verb_role`: a role word that is also the verb ("trinh sat khu nay"); ignored when it leaves no robot."""
    f = fold(text)
    ids = {r.robot_id.lower() for r in ctx.team}
    det_ids = {str(d.get('id', '')).lower() for d in ctx.detections}
    tokens = [t for t in ID_TOKEN.findall(f) if t not in det_ids]
    if tokens:
        if any(t not in ids for t in tokens):
            return 'unknown', []
        hit = [r.robot_id for r in ctx.team if r.robot_id.lower() in tokens]
        return ('ok' if len(hit) == 1 else 'ambiguous'), hit
    cand = list(ctx.team)
    seen = False
    for role, words in ROLE_WORDS.items():
        if has_any(f, words) and not (_retry is False and role == verb_role):
            seen = True
            cand = [r for r in cand if r.role == role]
    for typ, words in TYPE_WORDS.items():
        if has_any(f, words):
            seen = True
            cand = [r for r in cand if r.vehicle_type == typ]
            f = re.sub('|'.join(re.escape(w) for w in words), ' ', f)       # 'cho robot' must not also hit 'robot'
    if not seen:
        return ('all', [r.robot_id for r in ctx.team]) if has_any(f, ALL_WORDS) else ('none', [])
    if not cand and verb_role and _retry:
        return resolve_robot(text, ctx, verb_role, _retry=False)
    if not cand:
        return 'unknown', []
    return ('ok' if len(cand) == 1 else 'ambiguous'), [r.robot_id for r in cand]
