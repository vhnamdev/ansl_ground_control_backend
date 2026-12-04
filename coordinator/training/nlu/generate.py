"""Training data for the unified NLU (plan 2026-11-20 Task 1, spec 2026-11-20 unified NLU).

Rows: {'text', 'lang', 'kind', 'dir', 'acts' (list, or None = unknown, no loss), 'spans' (list of [start, end, tag],
or None = unknown, no tag loss), 'shape', 'gold' (or None), 'active'?}.
Sources: the command model B generator (task commands), new shapes (drive with optional numbers, yes / no,
clarify, negation) and the semantic v5 example sentences (intent only). Sentences equal to a sealed set sentence
(eval/data/*.jsonl) are skipped.

  python3 -m eval.nlu.generate --n 30000 --seed 0 --out <dir>      # train.jsonl + val.jsonl (10 %, + v5 VALIDATION)
"""
import argparse
import json
import random
from pathlib import Path

from eval.command_model import generate as bgen
from eval.nlu import phrases as ph
from eval.nlu import phrases_v2 as p2

KINDS = ('plan', 'drive', 'stop', 'status', 'cancel', 'refuse', 'clarify', 'yes', 'no')
DIRS = ('none', 'forward', 'left', 'right', 'reverse', 'faster', 'slower')
NUM_KEY = {'DIST': 'distance_m', 'DUR': 'duration_s', 'SPEED': 'speed_mps'}
NEW_SHAPES = {'drive': 10, 'drive_num': 8, 'yes': 3, 'no': 3, 'clarify': 4, 'negation': 4}
V2_SHAPES = {'stop2': 4, 'status2': 4, 'refuse_motion': 4, 'task_neg': 5, 'cancel_act': 4, 'person_any': 3,
             'distance2': 3, 'goto_obj2': 3, 'goto_words': 3, 'explore2': 3}
TYPO_P = .06
V5_KIND = {'forward': ('drive', 'forward', []), 'left': ('drive', 'left', []), 'right': ('drive', 'right', []),
           'reverse': ('drive', 'reverse', []), 'faster': ('drive', 'faster', []),
           'slower': ('drive', 'slower', []), 'stop': ('stop', 'none', []), 'status': ('status', 'none', []),
           'explore': ('plan', 'none', ['explore']), 'find': ('plan', 'none', ['find']),
           'go_to': ('plan', 'none', None), 'list': ('plan', 'none', ['list']),
           'distance': ('plan', 'none', ['distance']), 'cancel': ('cancel', 'none', []),
           'chat': ('refuse', 'none', []), 'unsupported': ('refuse', 'none', []),
           'unclear': ('clarify', 'none', [])}
SEALED = Path(__file__).resolve().parents[1] / 'data'


def _sealed():
    out = set()
    for f in SEALED.glob('*.jsonl'):
        with open(f, encoding='utf-8') as fh:
            out |= {bgen.norm(json.loads(l)['text']) for l in fh if l.strip()}
    return out


def _wrap(rng, lang, core, spans):
    pre, suf = rng.choice(ph.PREFIX[lang]), rng.choice(ph.SUFFIX[lang])
    return pre + core + suf, [[s + len(pre), e + len(pre), t] for s, e, t in spans]


def _number(rng, lang):
    """(value, text): digits, a decimal, or a number word."""
    r = rng.random()
    if r < .45:
        v = rng.randint(1, 10)
        return float(v), str(v)
    if r < .7:
        v = rng.choice([.2, .3, .4, .5, 1.5, 2.5])
        return v, (f'{v:g}' if lang != 'vi' or rng.random() < .5 else f'{v:g}'.replace('.', ','))
    v = rng.randint(1, 10)
    return float(v), ph.NUMBER_WORDS[lang][v]


def drive_row(rng, lang, with_number):
    d = rng.choice(DIRS[1:])
    verb = rng.choice(ph.DRIVE[lang][d])
    gold = {'tool': 'drive', 'direction': d}
    if not with_number:
        text, spans = _wrap(rng, lang, verb, [])
        return dict(kind='drive', dir=d, acts=[], spans=spans, gold=[gold], text=text, shape='drive')
    tag = rng.choice(ph.NUMBER_SLOTS[d])
    v, ntext = _number(rng, lang)
    if tag == 'SPEED' and v > 1.:                    # speeds are below 1 m/s on this vehicle
        v, ntext = .3, '0.3'
    where, tmpl = rng.choice(ph.NUMBER[lang][tag])
    if not ntext[0].isdigit() and ('{n}m' in tmpl or '{n} m' == tmpl):     # a unit symbol wants digits
        ntext = f'{v:g}'
    phrase = tmpl.replace('{n}', ntext)
    start = tmpl.index('{n}')
    if where == 'post':
        core = verb + ' ' + phrase
        span = [len(verb) + 1 + start, len(verb) + 1 + start + len(ntext), tag]
    else:
        core = phrase + verb
        span = [start, start + len(ntext), tag]
    text, spans = _wrap(rng, lang, core, [span])
    gold[NUM_KEY[tag]] = float(v)
    return dict(kind='drive', dir=d, acts=[], spans=spans, gold=[gold], text=text, shape='drive_num')


def negation_row(rng, lang):
    dirs = ['forward', 'left', 'right', 'reverse'] if lang == 'ko' else list(DIRS[1:])
    a = rng.choice(dirs)
    to_explore = rng.random() < .2
    b = 'explore' if to_explore else rng.choice([x for x in dirs if x != a])
    b_text = rng.choice(ph.EXPLORE[lang]) if to_explore else rng.choice(ph.DRIVE[lang][b])
    if lang == 'en':
        text = rng.choice(ph.NEG_EN).format(a=rng.choice(ph.DRIVE[lang][a]), b=b_text)
    elif lang == 'vi':
        text = rng.choice(ph.NEG_VI).format(a=rng.choice(ph.DRIVE[lang][a]), b=b_text)
    else:
        text = f'{ph.NEG_KO_NOUN[a]} 말고 ' + (b_text if to_explore else f'{ph.NEG_KO_NOUN[b]}으로 가')
    if to_explore:
        return dict(kind='plan', dir='none', acts=['explore'], spans=[], gold=[{'id': 'a', 'tool': 'explore'}],
                    text=text, shape='negation')
    return dict(kind='drive', dir=b, acts=[], spans=[], gold=[{'tool': 'drive', 'direction': b}], text=text,
                shape='negation')


def simple_row(rng, lang, kind, table, shape):
    text, _ = _wrap(rng, lang, rng.choice(table[lang]), []) if kind == 'clarify' else (rng.choice(table[lang]), [])
    return dict(kind=kind, dir='none', acts=[], spans=[], gold=None, text=text, shape=shape)


def new_row(shape, rng, lang):
    if shape == 'drive':
        return drive_row(rng, lang, False)
    if shape == 'drive_num':
        return drive_row(rng, lang, True)
    if shape == 'negation':
        return negation_row(rng, lang)
    return simple_row(rng, lang, shape, {'yes': ph.YES, 'no': ph.NO, 'clarify': ph.CLARIFY}[shape], shape)


def v5_rows(split='train'):
    from eval.control_language import data as v5
    src = v5.training_rows() if split == 'train' else v5.rows(v5.VALIDATION)
    out = []
    for r in src:
        kind, d, acts = V5_KIND[r['intent']]
        lang = 'ko' if any('가' <= c <= '힣' for c in r['text']) else (
            'vi' if any(ord(c) > 127 for c in r['text']) else 'en')
        out.append(dict(text=r['text'], lang=lang, kind=kind, dir=d, acts=acts, spans=None, shape='v5_' + r['intent'],
                        gold=None))
    return out


def render(template, slots):
    """Fill {name} slots; each slot is a list of (text, tag or None) pieces placed next to each other."""
    import re
    text, spans, pos = '', [], 0
    for m in re.finditer(r'\{(\w+)\}', template):
        text += template[pos:m.start()]
        for piece, tag in slots[m.group(1)]:
            if tag:
                spans.append([len(text), len(text) + len(piece), tag])
            text += piece
        pos = m.end()
    return text + template[pos:], spans


def _coord(rng, lang):
    v = rng.randint(-25, 25)
    if v < 0 and rng.random() < .6:
        return float(v), {'en': 'minus ', 'vi': 'âm ', 'ko': '마이너스 '}[lang] + str(-v)
    return float(v), str(v)


def _obj_text(g, label, colour):
    b = bgen.B()
    g.obj(b, label, colour)
    return b.build()


def v2_row(shape, rng, lang):
    g = bgen.Gen(rng, lang)
    row = dict(dir='none', acts=[], spans=[], gold=None, shape=shape)
    if shape in ('stop2', 'status2', 'refuse_motion', 'explore2'):
        table, kind, acts, gold = {'stop2': (p2.STOP, 'stop', [], [{'tool': 'stop'}]),
                                   'status2': (p2.STATUS, 'status', [], [{'id': 'a', 'tool': 'status'}]),
                                   'refuse_motion': (p2.REFUSE_MOTION, 'refuse', [], {'refuse': True}),
                                   'explore2': (p2.EXPLORE, 'plan', ['explore'], [{'id': 'a', 'tool': 'explore'}])}[shape]
        return dict(row, text=rng.choice(table[lang]), kind=kind, acts=acts, gold=gold)
    if shape == 'task_neg':
        template, keep = rng.choice(p2.TASK_NEG[lang])
        label = rng.choice(bgen.ph.LABELS)
        slots = {'o': [(rng.choice(bgen.ph.NOUN[lang][label]), None)]}
        gold = [{'id': 'a', 'tool': 'explore'}]
        if keep == 'go_to':
            (x, xs), (y, ys) = _coord(rng, lang), _coord(rng, lang)
            slots['xy'] = [(xs, 'X'), (', ', None), (ys, 'Y')]
            gold = [{'id': 'a', 'tool': 'go_to', 'x': x, 'y': y}]
        text, spans = render(template, slots)
        return dict(row, text=text, spans=spans, kind='plan', acts=[keep], gold=gold)
    if shape == 'cancel_act':
        tool = rng.choice(['explore', 'go_to'])
        tasks = [dict(tool='explore'), dict(tool='go_to', x=3., y=4.)]
        label, colour = g.rand_obj(colour_p=.5)
        tasks.append(dict(tool='find', label=label, color=colour))
        rng.shuffle(tasks)
        active = [dict(t, id=f'3{c}', status='running') for t, c in zip(tasks, 'abc')]
        target = next(a['id'] for a in active if a['tool'] == tool)
        return dict(row, text=rng.choice(p2.CANCEL_ACT[lang][tool]), kind='cancel', acts=[tool],
                    gold=[{'tool': 'cancel', 'task': target}], active=active)
    if shape == 'person_any':
        template, words = rng.choice(p2.PERSON_ANY[lang])
        text, spans = render(template, {'p': [(rng.choice(words), 'LABEL')]})
        return dict(row, text=text, spans=spans, kind='plan', acts=['find'],
                    gold=[{'id': 'a', 'tool': 'find', 'label': 'person', 'color': ''}])
    if shape == 'distance2':
        o1 = g.rand_obj()
        o2 = g.rand_obj(avoid=[o1])
        (t1, s1), (t2, s2) = _obj_text(g, *o1), _obj_text(g, *o2)
        template = rng.choice(p2.DISTANCE[lang])
        if lang == 'ko':
            template = template.replace('{rang}', bgen.particle(t1, 'rang')).replace('{I}', bgen.particle(t2, 'I'))
        template = template.replace('{}', '{a}', 1).replace('{}', '{b}', 1)
        pieces = lambda t, ss: [(t, None)] if not ss else _split(t, ss)  # noqa: E731
        text, spans = render(template, {'a': pieces(t1, s1), 'b': pieces(t2, s2)})
        gold = bgen.gold_plan(finds=[o1, o2], dist='them')
        return dict(row, text=text, spans=spans, kind='plan', acts=['distance', 'find'], gold=gold)
    if shape == 'goto_obj2':
        n = rng.randint(1, 40)
        text, spans = render(rng.choice(p2.GOTO_OBJ[lang]), {'n': [(str(n), 'OBJ')]})
        return dict(row, text=text, spans=spans, kind='plan', acts=['go_to_object'],
                    gold=[{'id': 'a', 'tool': 'go_to_object', 'object': n}])
    if shape == 'goto_words':
        (x, xs), (y, ys) = _coord(rng, lang), _coord(rng, lang)
        text, spans = render(rng.choice(p2.GOTO_WORDS[lang]), {'x': [(xs, 'X')], 'y': [(ys, 'Y')]})
        return dict(row, text=text, spans=spans, kind='plan', acts=['go_to'],
                    gold=[{'id': 'a', 'tool': 'go_to', 'x': x, 'y': y}])
    raise ValueError(shape)


def _split(text, spans):
    """Text with [start, end, tag] spans -> consecutive (piece, tag) pieces."""
    out, pos = [], 0
    for s, e, t in sorted(spans):
        if s > pos:
            out.append((text[pos:s], None))
        out.append((text[s:e], t))
        pos = e
    if pos < len(text):
        out.append((text[pos:], None))
    return out


def typo(row, rng):
    """Swap two neighbouring letters inside one word outside every span (length and offsets unchanged)."""
    import re
    spans = row['spans'] or []
    words = [m for m in re.finditer(r'[^\W\d_]{4,}', row['text'])
             if not any(m.start() < e and s < m.end() for s, e, _ in spans)]
    if not words:
        return False
    m = rng.choice(words)
    i = rng.randrange(m.start() + 1, m.end() - 2)
    t = row['text']
    row['text'] = t[:i] + t[i + 1] + t[i] + t[i + 2:]
    row['typo'] = True
    return True


def generate(n, seed=0, version=1):
    rng, sealed, rows = random.Random(seed), _sealed(), []
    shapes = {**bgen.SHAPES, **NEW_SHAPES, **(V2_SHAPES if version >= 2 else {})}
    names, weights = list(shapes), list(shapes.values())
    while len(rows) < n:
        lang = rng.choice(bgen.LANGS)
        shape = rng.choices(names, weights)[0]
        if shape in V2_SHAPES:
            row = dict(v2_row(shape, rng, lang), lang=lang)
        elif shape in NEW_SHAPES:
            row = dict(new_row(shape, rng, lang), lang=lang)
            if lang == 'vi' and rng.random() < .15 and not row['spans']:
                row['text'] = bgen.plain(row['text'])
        else:
            b, kind, acts, gold, active = bgen.make(shape, bgen.Gen(rng, lang))
            text, spans = b.build()
            if lang == 'vi' and rng.random() < .15:
                text = bgen.plain(text)
            row = dict(text=text, lang=lang, kind=kind, dir='none', acts=sorted(acts), spans=spans, shape=shape,
                       gold=gold)
            if active:
                row['active'] = active
        if rng.random() < .3 and lang != 'ko':
            row['text'] = row['text'][0].upper() + row['text'][1:]
        if version >= 2 and lang != 'ko' and rng.random() < TYPO_P:
            typo(row, rng)
        if bgen.norm(row['text']) in sealed:
            continue
        rows.append(row)
    return rows


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument('--n', type=int, default=30000)
    ap.add_argument('--seed', type=int, default=0)
    ap.add_argument('--out', required=True)
    ap.add_argument('--version', type=int, default=1)
    a = ap.parse_args()
    rows = generate(a.n, a.seed, a.version)
    cut = int(.9 * len(rows))
    sealed = _sealed()
    train = rows[:cut] + [r for r in v5_rows('train') if bgen.norm(r['text']) not in sealed]
    val = rows[cut:] + [r for r in v5_rows('val') if bgen.norm(r['text']) not in sealed]
    random.Random(a.seed).shuffle(train)
    out = Path(a.out)
    out.mkdir(parents=True, exist_ok=True)
    for name, part in (('train', train), ('val', val)):
        with open(out / f'{name}.jsonl', 'w', encoding='utf-8') as f:
            for r in part:
                f.write(json.dumps(r, ensure_ascii=False) + '\n')
    print(json.dumps(dict(train=len(train), val=len(val))))


if __name__ == '__main__':
    main()
