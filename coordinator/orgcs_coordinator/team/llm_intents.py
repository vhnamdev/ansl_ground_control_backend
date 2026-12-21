"""LLM understanding of team commands (2026-12-07), with the trained NLU reading as a hint and fallback.

The local LLM (ollama, e.g. qwen3:8b on the GCS GPU) only maps the sentence to the same acts the NLU knows,
with robot and target text. Execution, validation and safety stay in the planner/harness: nothing here steers.
A new tool only needs a line in ACTS (and its catalog sentence) to become reachable, no retraining.
"""
import logging

from .parser import Intent
from .nlu_assemble import SKILL_ACTS, TASK_ACTS
from ..planner.catalog import SKILLS, TOOLS

log = logging.getLogger(__name__)
ACTS = TASK_ACTS + SKILL_ACTS
SCHEMA = {
    'type': 'object',
    'properties': {
        'kind': {'type': 'string', 'enum': ['command', 'question', 'cancel', 'unclear', 'chat']},
        'intents': {'type': 'array', 'maxItems': 4, 'items': {
            'type': 'object',
            'properties': {'act': {'type': 'string', 'enum': list(ACTS)},
                           'robot': {'type': 'string'}, 'target': {'type': 'string'}},
            'required': ['act', 'robot', 'target']}},
        'reply': {'type': 'string'},
    },
    'required': ['kind', 'intents', 'reply'],
}
LANG = {'vi': 'Vietnamese', 'en': 'English', 'ko': 'Korean'}
# Acts that wait for a detection; only UAVs carry the detector (GCS runs no vision).
NEEDS_DETECTION = frozenset(('rescue', 'triage'))
NO_DETECTOR = dict(en='Note: no robot in this team has an object detector (only UAVs do), so nothing will be detected '
                      'and the search part cannot finish on its own.',
                   vi='Lưu ý: đội này không có robot nào có camera nhận diện (chỉ UAV có), nên sẽ không có phát hiện '
                      'nào và phần tìm kiếm không tự hoàn thành được.',
                   ko='참고: 이 팀에는 물체 탐지기가 있는 로봇이 없습니다(UAV만 있음). 탐지가 일어나지 않아 수색은 스스로 끝나지 않습니다.')
NOT_IN_TEAM = dict(en='{r} is not in this team ({team}). Which robot do you mean?',
                   vi='{r} không có trong đội ({team}). Bạn muốn robot nào?',
                   ko='{r}은(는) 이 팀에 없습니다 ({team}). 어느 로봇인가요?')


def _describe(act):
    if act in TOOLS:
        return TOOLS[act][0]
    return SKILLS.get(act, ((), ('',)))[1][0]


# Written for the prompt (not taken from any test set): one per situation the rules describe.
EXAMPLES = """Examples (team: uav-001 uav, ugv-001 ugv, qd-001 quadruped; detection p1 = person):
- "uav-001 get up in the air" -> command: takeoff uav-001
- "drone, stay where you are in the air" -> command: hold uav-001   (hover/stay = hold, never takeoff or land)
- "the quadruped should walk over to p1" -> command: go_to qd-001 p1
- "bring water to p1 with the ugv" -> command: deliver ugv-001 p1
- "everybody come back" -> command: recall
- "look for survivors around here" -> command: rescue
- "what is the drone up to?" -> question (no intents)
- "how much battery is left on ugv-001" -> question (no intents)
- "go" / "do it" / "make it move" -> unclear: ask what and which robot (no intents)
- "nice work everyone" -> chat (no intents)
"""


def prompt(text, ctx, st, hint=None):
    robots = '\n'.join(f"- {r['robot_id']}: {r['vehicle_type']}, role {r.get('role') or '-'}, "
                       f"{'online' if r.get('online') else 'offline'}, battery {r.get('battery_pct')}"
                       for r in st.robots.values()) or '- (none)'
    dets = '\n'.join(f"- {d['id']}: {d.get('label', '')} at {d['lat']:.6f},{d['lon']:.6f}" for d in ctx.detections) or '- (none)'
    acts = '\n'.join(f'- {a}: {_describe(a)}' for a in ACTS)
    uavs = [r['robot_id'] for r in st.robots.values() if r['vehicle_type'] == 'uav']
    detector = (f"YES: {', '.join(uavs)} can search for and recognise objects (use scout_area / spiral_search)."
                if uavs else 'NO: no UAV in this team, so no robot can recognise objects.')
    system = f"""You turn an operator's command for a robot team into actions. You never drive robots yourself:
the system checks and proposes every action. Use ONLY these actions:
{acts}

Team:
{robots}
Detections (things the UAV camera reported):
{dets}
Search area drawn: {'yes' if ctx.area else 'no'}
Object detector in the team: {detector}

First decide "kind":
- command: the operator asks robots to DO something specific -> intents.
- question: the operator asks about state, battery, position, what a robot is doing, whether something was found
  -> NO intents; the system answers from live data.
- unclear: an order with no clear action or no clear robot ("go", "do it", "send it", "move") -> NO intents, ask one
  short question in "reply".
- cancel: the operator withdraws or refuses ("cancel that", "never mind", "don't do it", "no") -> NO intents.
  Never turn a cancel into pause_mission or hold.
- chat: thanks, greetings, small talk -> NO intents.
Never turn a question or an unclear order into an action.

Rules:
- "robot": an exact robot id from the team, "all" when the operator means everyone / the whole team, or "" to let
  the system choose.
- "target": a detection id from the list, or "lat,lon", or "" when the action needs none.
- Only UAVs carry an object detector. Ground robots (ugv, quadruped) cannot recognise objects such as cars or
  colours. To find an object: if the team has a UAV, send it to search (scout_area); if not, return no intents and
  say no robot here can recognise it.
  Searching the drawn area for something = scout_area only.
- Use ONE action per thing the operator asks for; several only when they ask for several steps, listed in the
  order the operator wants them done (the system runs each after the previous one).
- For a team of only ground robots, scout_area means every ground robot explores on its own.
- If the operator mentions people to find, save or help (victim, injured, survivor, missing person), the actions
  MUST include rescue: it searches and sends robots by itself once a person is detected. Use go_to / orbit / deliver only with a target that is in the detections list or a
  lat,lon the operator gave; never with a thing that has not been detected yet.
- If only part of the request is possible, return the possible actions and say in "reply" which part cannot be done
  and why.
- explore / discover / search / look around an area = scout_area. patrol ONLY when the operator says patrol or guard
  the boundary. Circling one detection = orbit (needs that detection as target).
- If the command names a robot that is not in the team list, return no intents and say that robot is not in the team.
- If the command is unclear, unsafe or not covered by the actions, return no intents and ask one short question.
- "reply": one short sentence in {LANG.get(ctx.lang, 'English')} telling the operator what you will do or why not.
- Never invent robot or detection ids.

""" + EXAMPLES
    if hint:
        system += f"""
A fast classifier read this sentence as: {hint}. It is often right for short commands but may be wrong or miss part
of a longer sentence: use it only as a hint."""
    return [{'role': 'system', 'content': system}, {'role': 'user', 'content': text}]


def nlu_hint(pred):
    """Short text of the team NLU reading for the prompt, or None."""
    if not pred or not pred.get('kind'):
        return None
    acts = ', '.join(f'{a} {p:.2f}' for a, p in (pred.get('acts') or {}).items() if p >= 0.5) or 'none'
    spans = ', '.join(f'{s["tag"]}="{s["text"]}"' for s in pred.get('spans') or []) or 'none'
    return f'kind {pred["kind"]} ({pred.get("kind_p", 0):.2f}); actions {acts}; slots {spans}'


def schema(st):
    """SCHEMA with "robot" constrained to this team (decoding cannot produce "everyone" or an invented id)."""
    import copy
    s = copy.deepcopy(SCHEMA)
    s['properties']['intents']['items']['properties']['robot'] = {'type': 'string', 'enum': ['', 'all', *st.robots]}
    return s


def llm_intents(llm, text, ctx, st, pred=None):
    """-> (intents, reply). intents may be empty (reply then explains). None when the LLM is unavailable.
    A question becomes the read-only 'status' intent (answered from live data, never an action)."""
    try:
        out = llm(prompt(text, ctx, st, nlu_hint(pred)), schema(st))
    except Exception as exc:          # ollama down / timeout: the caller keeps the NLU answer
        log.warning('LLM fallback failed: %r', exc)
        return None
    if not isinstance(out, dict):
        return None
    kind = out.get('kind')
    if kind == 'question':
        # The answer comes from live data only: the model's own reply could state a robot's state it never saw.
        return [Intent('status', 'tool')], ''
    if kind in ('unclear', 'chat', 'cancel'):
        return [], str(out.get('reply') or '').strip()
    ids = {r.lower(): r for r in st.robots}
    dets = {str(d['id']).lower(): str(d['id']) for d in ctx.detections}
    intents = []
    for i in (out.get('intents') or [])[:4]:
        act = i.get('act') if isinstance(i, dict) else None
        if act not in ACTS:
            continue
        robot = str(i.get('robot') or '').strip()
        if robot and robot.lower() not in ids and robot.lower() not in ('all', 'team'):
            # An invented robot: ask back with our own words (the LLM's reply may claim it is moving).
            return [], NOT_IN_TEAM.get(ctx.lang, NOT_IN_TEAM['en']).format(r=robot, team=', '.join(st.robots))
        target = str(i.get('target') or '').strip()
        robot = ids.get(robot.lower(), robot)
        if act in SKILL_ACTS:
            intents.append(Intent(act, 'skill', robot, target,
                                  detection_id=dets.get(target.lower(), '') if act == 'rescue' else ''))
        else:
            intents.append(Intent(act, 'tool', robot, target))
    if any(it.name == 'rescue' for it in intents):
        # rescue already searches the area (UAV scout / ground strips): a separate scout would double the job
        intents = [it for it in intents if it.name != 'scout_area']
    seen, unique = set(), []
    for it in intents:                   # the model sometimes repeats an act verbatim
        k = (it.name, it.robot_text, it.target_text)
        if k not in seen:
            seen.add(k)
            unique.append(it)
    return unique, str(out.get('reply') or '').strip()


def detector_note(intents, st, lang):
    """Fixed warning (any understanding path) when the plan waits for detections no robot here can make."""
    if any(it.name in NEEDS_DETECTION for it in intents) and not any(
            r['vehicle_type'] == 'uav' for r in st.robots.values()):
        return NO_DETECTOR.get(lang, NO_DETECTOR['en'])
    return ''


# Acts that use a TARGET / LAT,LON slot. Anything else leaves such a slot unused.
TAKES_TARGET = frozenset(('go_to', 'orbit', 'spiral_search', 'deliver', 'rescue', 'regroup', 'triage'))


