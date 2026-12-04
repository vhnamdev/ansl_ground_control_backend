"""Plan validation (ideas from the UGV validate_plan): unique ids, known `after` refs, no cycles, each task valid."""
from .tools import Invalid, validate_task

MAX_TASKS = 16


def validate_plan(tasks, ctx):
    """Raises Invalid; returns tasks unchanged."""
    if not tasks or len(tasks) > MAX_TASKS:
        raise Invalid('refuse', 'bad_plan')
    ids = [t['id'] for t in tasks]
    for i in ids:
        if ids.count(i) > 1:
            raise Invalid('refuse', 'dup', id=i)
    for t in tasks:
        for a in t.get('after', []):
            if a not in ids:
                raise Invalid('refuse', 'ref', id=t['id'], ref=a)
    deps = {t['id']: list(t.get('after', [])) for t in tasks}
    state = {}

    def visit(n):
        if state.get(n) == 1:
            raise Invalid('refuse', 'cycle')
        if state.get(n) == 2:
            return
        state[n] = 1
        for d in deps[n]:
            visit(d)
        state[n] = 2
    for n in deps:
        visit(n)
    for t in tasks:
        validate_task(t, ctx)
    return tasks
