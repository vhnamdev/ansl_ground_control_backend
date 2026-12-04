# Vendored from multi_agent_ugv/ugv_ws/src/ugv_coordinator/ugv_coordinator/plan.py, copied 2026-11-30.
# Modifications: none to logic; only the package name in the (relative) imports is unchanged. No ROS dependency.
"""Plan validation: a proposed plan is only sent to the robot if it passes the checks here.

A plan is {"tool": "plan", "tasks": [{"id": "a", "tool": ..., ...}, ...]}; a single tool call is a one-task plan.
A string argument naming a task id ("a") means "the object that task found" and makes a dependency; numbers stay map
object ids. Ids get the operator turn as prefix ("1a"), so plans added during a running one never collide.
"""
from .events import josa, ko_object, vi_object
from .tools import REASONS_KO, REASONS_VI, validate

MAX_FINDS = 4
REF_ARGS = {'distance': ('a', 'b'), 'go_to_object': ('object',)}
OPEN = ('pending', 'running')
REASONS_EN = {'dup': 'two tasks share the id "{}"', 'ref': 'task "{}" refers to an unknown task "{}"',
              'cycle': 'the tasks wait for each other in a loop',
              'finds': 'I can search for at most {} things at once', 'cancel': 'there is no task "{}"'}


def _reason(key, lang, *args):
    table = {'vi': REASONS_VI, 'ko': REASONS_KO}.get(lang, REASONS_EN)
    return table[key].format(*args)


def validate_plan(call, active=(), lang='en', turn=1):
    """Returns (True, tasks) or (False, reason in `lang`). Each task: id '<turn><id>', tool, its validated fields,
    'deps' (ids it waits for) and 'refs' ({argument: task id}). stop and cancel come back with id None."""
    if not isinstance(call, dict):
        return validate(call, lang=lang)
    tool = str(call.get('tool', '')).lower()
    active_ids = {t['id'] for t in active}
    if tool == 'stop':
        return True, [{'id': None, 'tool': 'stop'}]
    if tool == 'cancel':
        tid = str(call.get('task', ''))
        if tid not in active_ids:
            return False, _reason('cancel', lang, tid)
        return True, [{'id': None, 'tool': 'cancel', 'task': tid}]
    if tool == 'plan':
        raw = call.get('tasks')
        if not isinstance(raw, list) or not raw or not all(isinstance(t, dict) for t in raw):
            return validate({'tool': 'plan'}, lang=lang)
        items = [(str(t.get('id', '')), {k: v for k, v in t.items() if k not in ('id', 'after')}, t.get('after'))
                 for t in raw]
    else:                                                  # one tool call: its own 'id' is an object id
        body = dict(call)
        if body.get('tool') == 'go_to_object' and 'object' not in body and 'id' in body:
            body['object'] = body.pop('id')
        items = [('a', body, None)]
    seen = set()
    for lid, _, _ in items:
        if lid in seen:
            return False, _reason('dup', lang, lid)
        seen.add(lid)

    # 1. each task's own fields (string references replaced by a placeholder so the check passes)
    checked = []
    for lid, body, after in items:
        body = dict(body)
        tool_i = str(body.get('tool', '')).lower()
        local_refs = {}
        for arg in REF_ARGS.get(tool_i, ()):
            if isinstance(body.get(arg), str) and not _is_number(body[arg]):
                local_refs[arg] = body[arg]
                body[arg] = 0
        ok, out = validate(body, lang=lang)
        if not ok:
            return False, out
        after = after if isinstance(after, list) else ([after] if after else [])
        checked.append((lid, out, local_refs, [str(a) for a in after]))

    # 2. the LLM sometimes repeats searches that are already running: those map to the running task
    same = {}
    for lid, out, _, _ in checked:
        for t in active:
            if t.get('status') in OPEN and t.get('tool') == out['tool'] and out['tool'] in ('find', 'explore') and \
                    (out['tool'] == 'explore' or (t.get('label', '') == out.get('label', '') and
                                                  t.get('color', '') == out.get('color', ''))):
                same[lid] = t['id']
                break

    def resolve(owner, ref):
        if ref in same:
            return same[ref]
        if ref in seen:
            return f'{turn}{ref}'
        if ref in active_ids:
            return ref
        raise LookupError(_reason('ref', lang, owner, ref))

    # 3. references and dependencies
    tasks = []
    try:
        for lid, out, local_refs, after in checked:
            if lid in same:
                continue
            refs = {arg: resolve(lid, r) for arg, r in local_refs.items()}
            out.update(refs)
            out['id'], out['refs'] = f'{turn}{lid}', refs
            out['deps'] = sorted({resolve(lid, a) for a in after} | set(refs.values()))
            tasks.append(out)
    except LookupError as e:
        return False, str(e)
    if _has_cycle(tasks):
        return False, _reason('cycle', lang)
    finds = sum(t['tool'] == 'find' for t in tasks) + sum(t.get('tool') == 'find' and t.get('status') in OPEN
                                                         for t in active)
    if finds > MAX_FINDS:
        return False, _reason('finds', lang, MAX_FINDS)
    return True, tasks


def _is_number(v):
    try:
        float(v)
        return True
    except ValueError:
        return False


def _has_cycle(tasks):
    deps = {t['id']: [d for d in t['deps']] for t in tasks}
    state = {}

    def visit(i):
        if state.get(i) == 1:
            return True
        if state.get(i) == 2 or i not in deps:
            return False
        state[i] = 1
        if any(visit(d) for d in deps[i]):
            return True
        state[i] = 2
        return False
    return any(visit(i) for i in deps)


# ---- one spoken sentence for an accepted plan ----

def _what(t):
    return f"{t.get('color', '')} {t.get('label', '') or 'target'}".strip()


def _en_object(t):
    c, label = t.get('color', ''), t.get('label', '') or 'target'
    return f'the person in {c}' if label == 'person' and c else f'the {_what(t)}'


def _join(items, word):
    return items[0] if len(items) == 1 else ', '.join(items[:-1]) + f' {word} ' + items[-1]


def _later(t, ids, lang):
    """Clause for a task that waits for others."""
    tool = t['tool']
    between = tool == 'distance' and set(t['refs']) == {'a', 'b'}
    if lang == 'vi':
        return {'distance': 'đo khoảng cách giữa chúng' if between else f"đo khoảng cách giữa vật {t.get('a')} và {t.get('b')}",
                'go_to': f"đi tới ({t.get('x', 0):g}, {t.get('y', 0):g})", 'go_to_object': 'đi tới đó',
                'list': 'xem trên bản đồ có gì', 'status': 'báo trạng thái', 'explore': 'khám phá khu vực'}.get(tool, tool)
    if lang == 'ko':
        return {'distance': '둘 사이의 거리를 잴게요' if between else f"{t.get('a')}번과 {t.get('b')}번 사이의 거리를 잴게요",
                'go_to': f"({t.get('x', 0):g}, {t.get('y', 0):g})로 갈게요", 'go_to_object': '그쪽으로 갈게요',
                'list': '지도를 확인할게요', 'status': '상태를 알려 드릴게요', 'explore': '구역을 탐색할게요'}.get(tool, tool)
    return {'distance': 'measure the distance between them' if between else
            f"measure the distance between objects {t.get('a')} and {t.get('b')}",
            'go_to': f"go to ({t.get('x', 0):g}, {t.get('y', 0):g})", 'go_to_object': 'go there',
            'list': 'list what is on the map', 'status': 'report my status', 'explore': 'explore the area'}.get(tool, tool)


def plan_summary(tasks, lang='en'):
    """'I will look for the red car and the person in black, then measure the distance between them.'"""
    tasks = [t for t in tasks if t.get('id')]
    first = [t for t in tasks if not t['deps']]
    later = [t for t in tasks if t['deps']]
    finds = [t for t in first if t['tool'] == 'find']
    others = [t for t in first if t['tool'] != 'find']
    ids = {t['id'] for t in tasks}
    if lang == 'ko':
        head = ''
        if finds:
            names = [ko_object(_what(t)) for t in finds]
            joined = ''.join(n + josa(n, '과 ', '와 ') for n in names[:-1]) + names[-1]
            head = joined + josa(joined, '을', '를')
        rest = [_later(t, ids, 'ko') for t in others + later]
        if head and rest:
            return f'{head} 찾은 다음 ' + ', '.join(rest) + '.'
        if head:
            return f'{head} 찾아볼게요.'
        return ', '.join(rest) + '.'
    if lang == 'vi':
        parts = []
        if finds:
            parts.append('tìm ' + _join([vi_object(_what(t)) for t in finds], 'và'))
        parts += [_later(t, ids, 'vi') for t in others]
        s = 'Mình sẽ ' + _join(parts, 'và') if parts else 'Mình sẽ'
        for t in later:
            s += ', rồi ' + _later(t, ids, 'vi')
        return s + '.'
    parts = []
    if finds:
        parts.append('look for ' + _join([_en_object(t) for t in finds], 'and'))
    parts += [_later(t, ids, 'en') for t in others]
    s = 'I will ' + _join(parts, 'and') if parts else 'I will'
    for t in later:
        s += ', then ' + _later(t, ids, 'en')
    return s + '.'
