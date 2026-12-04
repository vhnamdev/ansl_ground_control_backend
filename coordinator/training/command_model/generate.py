"""Generated training data for the command model (spec 2026-11-16 trained command model, 3E).

Each row: {'text', 'lang', 'kind', 'acts': [...], 'spans': [[start, end, tag]], 'shape', 'gold', 'active'?}. The
generator places every span itself, so the labels are exact; 'gold' is the plan in the decomposition sets' format.
Sentences equal to any human-written set sentence are skipped (the human sets are never training data).

  python3 -m eval.command_model.generate --n 22000 --seed 0 --out <dir>    # train.jsonl 20 k + val.jsonl 2 k
"""
import argparse
import glob
import json
import random
import re
import unicodedata
from pathlib import Path

from . import phrases as ph

ACTS = ('find', 'go_to', 'go_to_object', 'explore', 'list', 'distance')
LANGS = ('en', 'vi', 'ko')
SHAPES = {'find1': 12, 'find2': 7, 'find3': 3, 'find_goto': 6, 'find_gotoobj': 5, 'find2_distance': 4,
          'find_list': 3, 'landmark': 4, 'unknown_obj': 3, 'colour_only': 3, 'goto': 4, 'obj_goto': 3,
          'obj_distance': 3, 'explore': 3, 'explore_list': 3, 'explore_find': 3, 'list': 4, 'status': 4, 'stop': 4,
          'cancel': 5, 'refuse_q': 7, 'refuse_chat': 4, 'refuse_ability': 4, 'find_check': 3, 'find_described': 3}
QUESTION_SHAPES = {'refuse_q', 'status', 'obj_distance'}
HUMAN = Path(__file__).resolve().parents[1] / 'data'


def norm(t):
    return ' '.join(re.sub(r'[^\w\s]', ' ', t.lower()).split())


def plain(text):
    """Vietnamese without tone marks, one character per character (span offsets stay valid)."""
    return ''.join(unicodedata.normalize('NFD', ch)[0] for ch in text.replace('đ', 'd').replace('Đ', 'D'))


def batchim(word):
    c = word[-1]
    if '가' <= c <= '힣':
        return (ord(c) - 0xAC00) % 28 != 0
    return c in '013678'                       # 영 일 삼 육 칠 팔


class B:
    """Pieces (text, tag, glue) joined with single spaces; glue pieces and punctuation attach to the previous one."""

    def __init__(self):
        self.parts = []

    def add(self, text, tag=None, glue=False):
        text = text.strip()
        if text:
            self.parts.append((text, tag, glue or text[0] in ',.?!'))
        return self

    def last(self):
        return self.parts[-1][0] if self.parts else ''

    def build(self):
        text, spans = '', []
        for t, tag, glue in self.parts:
            if text and not glue:
                text += ' '
            if tag:
                spans.append([len(text), len(text) + len(t), tag])
            text += t
        return text, spans


def particle(word, kind):
    b = batchim(word)
    if kind == 'R':                            # 으로 after a final consonant other than ㄹ (and 1, 7, 8: 일 칠 팔)
        c = word[-1]
        rieul = ('가' <= c <= '힣' and (ord(c) - 0xAC00) % 28 == 8) or c in '178'
        return '으로' if b and not rieul else '로'
    return {'O': '을' if b else '를', 'T': '은' if b else '는', 'I': '이' if b else '가', 'and': '과' if b else '와',
            'rang': '이랑' if b else '랑'}[kind]


def fill(b, template, fillers, lang):
    """Template text with '{}' slots; fillers: callables f(b, glue). Korean '{O}' / '{T}' / '{R}' after a slot: particle."""
    parts = template.split('{}')
    for i, part in enumerate(parts):
        if i > 0:
            m = re.match(r'\{([OTRI])\}', part)
            if m:
                b.add(particle(b.last(), m.group(1)), glue=True)
                part = part[m.end():]
        glue_next = bool(part) and not part.endswith(' ')
        if part.strip():
            b.add(part, glue=i > 0 and not part.startswith(' '))
        if i < len(fillers):
            fillers[i](b, glue_next and i < len(parts) - 1 and bool(part))


class Gen:
    def __init__(self, rng, lang):
        self.r, self.lang = rng, lang

    def pick(self, xs):
        return self.r.choice(xs)

    # ---- objects ----
    def rand_obj(self, colour_p=.75, avoid=()):
        while True:
            o = (self.pick(ph.LABELS), self.pick(ph.COLOURS) if self.r.random() < colour_p else '')
            if o not in avoid:
                return o

    def noun(self, label):
        if self.lang == 'vi' and self.r.random() < .08:
            return self.pick(ph.NOUN['en'][label])             # code-switching
        return self.pick(ph.NOUN[self.lang][label])

    def obj(self, b, label, colour, glue=False, det=True, unknown=None):
        r, lang = self.r, self.lang
        noun = unknown or self.noun(label)
        csurf = self.pick(ph.COLOUR[lang][colour]) if colour else ''
        if lang == 'en':
            d = self.pick(['the', 'the', 'a', 'any', 'that', '']) if det else ''
            first = csurf if (colour and not (label == 'person' and r.random() < .5)) else noun
            if d == 'a' and first[0] in 'aeiou':
                d = 'an'
            b.add(d, glue=glue)
            g = glue and not d
            if colour and label == 'person' and first == noun:
                b.add(noun, 'LABEL', glue=g)
                how = self.pick(['in', 'wearing', 'dressed in', 'in a', 'wearing a'])
                b.add(how).add(csurf, 'COLOR')
                if how.endswith(' a') or (how == 'wearing' and r.random() < .5):
                    b.add(self.pick(['shirt', 'jacket', 'coat', 'hoodie']))
            elif colour and r.random() < .12:
                b.add(noun, 'LABEL', glue=g).add(self.pick(['that is', 'which is', 'painted'])).add(csurf, 'COLOR')
            elif colour:
                b.add(csurf, 'COLOR', glue=g).add(noun, 'LABEL')
            else:
                b.add(noun, 'LABEL', glue=g)
        elif lang == 'vi':
            person = label == 'person' and not unknown
            cls = self.pick(['', '', 'một'] if person else ['chiếc', 'cái', 'một chiếc', 'con', '', ''])
            if unknown:
                cls = ''
            b.add(cls, glue=glue)
            b.add(noun, 'LABEL', glue=glue and not cls)
            if colour:
                b.add(self.pick(['mặc áo', 'mặc đồ', 'áo', 'mặc']) if person and r.random() < .7 else
                      self.pick(['', 'màu', 'màu']))
                b.add(csurf, 'COLOR')
        else:
            if colour and label == 'person' and not unknown and r.random() < .5:
                b.add(csurf, 'COLOR', glue=glue).add(self.pick(['옷을 입은', '옷 입은'])).add(noun, 'LABEL')
            elif colour:
                b.add(csurf, 'COLOR', glue=glue).add(noun, 'LABEL')
            else:
                b.add(noun, 'LABEL', glue=glue)

    def objs(self, b, objs, glue=False):
        for i, (l, c) in enumerate(objs):
            if i:
                if self.lang == 'ko':
                    k = self.pick(['rang', 'and', 'hago', ','])
                    if k == 'hago':
                        b.add('하고', glue=True)
                    elif k == ',':
                        b.add(',')
                    else:
                        b.add(particle(b.last(), k), glue=True)
                else:
                    join = self.pick(ph.EN_AND if self.lang == 'en' else ph.VI_AND)
                    if i == len(objs) - 1 or join.strip() != ',':
                        b.add(join)
                    else:
                        b.add(',')
            self.obj(b, l, c, glue=glue and i == 0)

    # ---- clauses ----
    def find_clause(self, b, objs, then=False):
        lang = self.lang
        if lang == 'ko':
            self.objs(b, objs)
            b.add(particle(b.last(), 'O'), glue=True)
            b.add(self.pick(ph.KO_THEN) if then else self.pick(ph.FIND_VERB['ko']))
        else:
            b.add(self.pick(ph.PRE[lang]))
            b.add(self.pick(ph.FIND_VERB[lang]))
            self.objs(b, objs)

    def then(self, b):
        if self.lang != 'ko':
            b.add(self.pick(ph.EN_THEN if self.lang == 'en' else ph.VI_THEN))

    def xy(self, b, glue=False):
        vals = []
        for i in range(2):
            v = self.r.randint(-40, 40) + (.5 if self.r.random() < .15 else 0.)
            s = f'{abs(v):g}'
            if v < 0:
                s = (ph.NEG[self.lang] + s) if self.r.random() < .25 else '-' + s
            if i:
                b.add(',')
            b.add(s, 'X' if i == 0 else 'Y', glue=glue and i == 0)
            vals.append(float(v))
        return vals

    def post(self, b):
        b.add(self.pick(ph.POST[self.lang]))


def gold_plan(explore=False, finds=(), go_to=None, go_obj=None, dist=None, lst=False):
    tasks, ids = [], iter('abcdefghij')
    if explore:
        tasks.append(dict(id=next(ids), tool='explore'))
    fids = []
    for label, colour in finds:
        fids.append(next(ids))
        tasks.append(dict(id=fids[-1], tool='find', label=label, color=colour))
    work = [t['id'] for t in tasks]
    if go_to is not None:
        t = dict(id=next(ids), tool='go_to', x=go_to[0], y=go_to[1])
        if fids:
            t['after'] = list(fids)
        tasks.append(t)
    if go_obj is not None:
        tasks.append(dict(id=next(ids), tool='go_to_object', object=fids[0] if go_obj == 'it' else go_obj))
    if dist is not None:
        a, b_ = (fids[0], fids[1]) if dist == 'them' else dist
        tasks.append(dict(id=next(ids), tool='distance', a=a, b=b_))
    if lst:
        t = dict(id=next(ids), tool='list')
        if work:
            t['after'] = list(work)
        tasks.append(t)
    return tasks


def make(shape, g):
    """(builder, kind, acts, gold, active) for one row."""
    b, lang, r = B(), g.lang, g.r
    acts, active = [], None
    if shape in ('find1', 'find2', 'find3'):
        objs = []
        for _ in range(int(shape[-1])):
            objs.append(g.rand_obj(avoid=objs))
        g.find_clause(b, objs)
        g.post(b)
        return b, 'plan', ['find'], gold_plan(finds=objs), None
    if shape in ('find_goto', 'find_gotoobj', 'find2_distance', 'find_list'):
        n = 2 if shape == 'find2_distance' else (1 if shape == 'find_gotoobj' else r.choice([1, 1, 2]))
        objs = []
        for _ in range(n):
            objs.append(g.rand_obj(avoid=objs))
        if shape == 'find_goto' and lang == 'en' and r.random() < .25:
            b.add(r.choice(['once you have found', 'after you find', 'when you find']))
            g.objs(b, objs)
            b.add(',')
            vals = []
            fill(b, g.pick(ph.GO_TO['en']), [lambda b_, gl: vals.extend(g.xy(b_, gl))], lang)
            return b, 'plan', ['find', 'go_to'], gold_plan(finds=objs, go_to=vals), None
        g.find_clause(b, objs, then=True)
        g.then(b)
        if shape == 'find_goto':
            vals = []
            fill(b, g.pick(ph.GO_TO[lang]), [lambda b_, gl: vals.extend(g.xy(b_, gl))], lang)
            return b, 'plan', ['find', 'go_to'], gold_plan(finds=objs, go_to=vals), None
        if shape == 'find_gotoobj':
            b.add(g.pick(ph.GO_IT[lang]))
            return b, 'plan', ['find', 'go_to_object'], gold_plan(finds=objs, go_obj='it'), None
        if shape == 'find2_distance':
            b.add(g.pick(ph.DIST_IT[lang]))
            return b, 'plan', ['find', 'distance'], gold_plan(finds=objs, dist='them'), None
        b.add(g.pick(ph.LIST[lang]))
        return b, 'plan', ['find', 'list'], gold_plan(finds=objs, lst=True), None
    if shape == 'landmark':
        target = g.rand_obj()
        use_label = r.random() < .6
        lm = g.rand_obj(colour_p=.4, avoid=[target]) if use_label else None

        def landmark(b_, glue=False):
            if not use_label:
                b_.add(g.pick(ph.PLACE[lang]), glue=glue)
                return
            surf = g.noun(lm[0])
            if lm[1]:
                c = g.pick(ph.COLOUR[lang][lm[1]])
                surf = f'{surf} {c}' if lang == 'vi' else f'{c} {surf}'
            if lang == 'en':
                b_.add('the', glue=glue)
                glue = False
            b_.add(surf, 'LANDMARK', glue=glue)
        if lang == 'ko':
            landmark(b)
            b.add(g.pick(ph.REL['ko']))
            g.obj(b, *target)
            b.add(particle(b.last(), 'O'), glue=True)
            b.add(g.pick(ph.FIND_VERB['ko']))
        else:
            b.add(g.pick(ph.PRE[lang])).add(g.pick(ph.FIND_VERB[lang]))
            g.obj(b, *target)
            b.add(g.pick(ph.REL[lang]))
            landmark(b)
        return b, 'plan', ['find'], gold_plan(finds=[target]), None
    if shape == 'unknown_obj':
        noun = g.pick(ph.UNKNOWN[lang])
        colour = g.pick(ph.COLOURS) if r.random() < .3 else ''
        if lang == 'ko':
            g.obj(b, '', colour, unknown=noun)
            b.add(particle(b.last(), 'O'), glue=True)
            b.add(g.pick(ph.FIND_VERB['ko']))
        else:
            b.add(g.pick(ph.PRE[lang])).add(g.pick(ph.FIND_VERB[lang]))
            g.obj(b, '', colour, unknown=noun)
            g.post(b)
        return b, 'plan', ['find'], {'refuse': True}, None      # validation refuses the object with its reason
    if shape == 'colour_only':
        c = g.pick(ph.COLOURS)
        cs = g.pick(ph.COLOUR[lang][c])
        if lang == 'en':
            b.add(g.pick(ph.PRE['en'])).add(g.pick(ph.FIND_VERB['en'])).add(g.pick(['something', 'anything']))
            b.add(cs, 'COLOR')
        elif lang == 'vi':
            b.add(g.pick(ph.FIND_VERB['vi'])).add(g.pick(['thứ gì đó màu', 'cái gì màu', 'vật màu'])).add(cs, 'COLOR')
        else:
            b.add(cs, 'COLOR').add(g.pick(['거', '물건을', '것을'])).add(g.pick(ph.FIND_VERB['ko']))
        return b, 'plan', ['find'], gold_plan(finds=[('', c)]), None
    if shape == 'goto':
        vals = []
        b.add(g.pick(ph.PRE[lang]))
        fill(b, g.pick(ph.GO_TO[lang]), [lambda b_, gl: vals.extend(g.xy(b_, gl))], lang)
        g.post(b)
        return b, 'plan', ['go_to'], gold_plan(go_to=vals), None
    if shape == 'obj_goto':
        n = r.randint(1, 20)
        fill(b, g.pick(ph.GO_OBJ[lang]), [lambda b_, gl: b_.add(str(n), 'OBJ', glue=gl)], lang)
        return b, 'plan', ['go_to_object'], gold_plan(go_obj=n), None
    if shape == 'obj_distance':
        a, c = r.sample(range(1, 20), 2)
        fill(b, g.pick(ph.DIST_OBJ[lang]), [lambda b_, gl: b_.add(str(a), 'OBJ', glue=gl),
                                            lambda b_, gl: b_.add(str(c), 'OBJ', glue=gl)], lang)
        return b, 'plan', ['distance'], gold_plan(dist=(a, c)), None
    if shape == 'explore':
        b.add(g.pick(ph.PRE[lang])).add(g.pick(ph.EXPLORE[lang]))
        g.post(b)
        return b, 'plan', ['explore'], gold_plan(explore=True), None
    if shape == 'explore_list':
        b.add(g.pick(ph.PRE[lang])).add(g.pick(ph.EXPLORE[lang]))
        g.then(b)
        b.add(g.pick(ph.LIST[lang]))
        return b, 'plan', ['explore', 'list'], gold_plan(explore=True, lst=True), None
    if shape == 'explore_find':
        o = g.rand_obj()
        fill(b, g.pick(ph.EXPLORE_WHILE[lang]), [lambda b_, gl: g.obj(b_, *o, glue=gl)], lang)
        return b, 'plan', ['explore', 'find'], gold_plan(explore=True, finds=[o]), None
    if shape == 'list':
        b.add(g.pick(ph.LIST[lang] + ph.LIST_ALONE[lang]))
        return b, 'plan', ['list'], gold_plan(lst=True), None
    if shape == 'status':
        b.add(g.pick(ph.STATUS[lang]))
        return b, 'status', [], [{'id': 'a', 'tool': 'status'}], None
    if shape == 'stop':
        b.add(g.pick(ph.STOP[lang]))
        return b, 'stop', [], [{'tool': 'stop'}], None
    if shape == 'cancel':
        target = g.rand_obj(colour_p=.5)
        others = []
        for _ in range(r.choice([1, 1, 2])):
            o = g.rand_obj(colour_p=.5, avoid=others)
            while o[0] == target[0]:
                o = g.rand_obj(colour_p=.5, avoid=others)
            others.append(o)
        ids = [f'1{c}' for c in 'abc'][:len(others) + 1]
        tasks_ = others[:]
        pos = r.randrange(len(tasks_) + 1)
        tasks_.insert(pos, target)
        active = [dict(id=i, tool='find', status='running', label=l, color=c) for i, (l, c) in zip(ids, tasks_)]
        fill(b, g.pick(ph.CANCEL[lang]), [lambda b_, gl: g.obj(b_, *target, glue=gl)], lang)
        return b, 'cancel', [], [{'tool': 'cancel', 'task': ids[pos]}], active
    if shape == 'find_check':
        o = g.rand_obj()
        fill(b, g.pick(ph.CHECK[lang]), [lambda b_, gl: g.obj(b_, *o, glue=gl)], lang)
        return b, 'plan', ['find'], gold_plan(finds=[o]), None
    if shape == 'find_described':
        c = g.pick(ph.COLOURS)
        slots = {'p': lambda: b.add(g.pick(ph.PERSON_REF[lang]), 'LABEL'),
                 'c': lambda: b.add(g.pick(ph.COLOUR[lang][c]), 'COLOR'),
                 'r': lambda: b.add(g.pick(ph.PRONOUN[lang]))}
        for piece in re.split(r'(\{\w\})', g.pick(ph.DESCRIBED[lang])):
            m = re.fullmatch(r'\{(\w)\}', piece)
            if m and m.group(1) in slots:
                slots[m.group(1)]()
            elif m:
                b.add(particle(b.last(), m.group(1)), glue=True)
            elif piece.strip():
                b.add(piece, glue=not piece.startswith(' ') and bool(b.parts))
        return b, 'plan', ['find'], gold_plan(finds=[('person', c)]), None
    if shape == 'refuse_q':
        o = g.rand_obj()
        fill(b, g.pick(ph.ASK[lang]), [lambda b_, gl: g.obj(b_, *o, glue=gl)], lang)
        return b, 'refuse', [], {'refuse': True}, None
    if shape == 'refuse_chat':
        b.add(g.pick(ph.CHAT[lang]))
        return b, 'refuse', [], {'refuse': True}, None
    if shape == 'refuse_ability':
        b.add(g.pick(ph.PRE[lang])).add(g.pick(ph.ABILITY[lang]))
        return b, 'refuse', [], {'refuse': True}, None
    raise ValueError(shape)


def _human():
    out = set()
    for f in glob.glob(str(HUMAN / 'decomposition_*.jsonl')):
        with open(f, encoding='utf-8') as fh:
            out |= {norm(json.loads(l)['text']) for l in fh if l.strip()}
    return out


def generate(n, seed=0, langs=LANGS):
    rng, human, rows = random.Random(seed), _human(), []
    names, weights = list(SHAPES), list(SHAPES.values())
    while len(rows) < n:
        lang = rng.choice(langs)
        shape = rng.choices(names, weights)[0]
        b, kind, acts, gold, active = make(shape, Gen(rng, lang))
        text, spans = b.build()
        if lang == 'vi' and rng.random() < .15:
            text = plain(text)
        if lang != 'ko' and rng.random() < .3:
            text = text[0].upper() + text[1:]
            if text[-1] not in '?!.':
                text += '?' if shape in QUESTION_SHAPES else '.'
        elif lang == 'ko' and rng.random() < .2 and text[-1] not in '?!.':
            text += '?' if shape in QUESTION_SHAPES else '.'
        if norm(text) in human:
            continue
        row = dict(text=text, lang=lang, kind=kind, acts=sorted(acts), spans=spans, shape=shape, gold=gold)
        if active:
            row['active'] = active
        rows.append(row)
    return rows


def reproject(row, text):
    """The row with `text` in place of its text when every span's surface is found again, in order; else None."""
    spans, pos = [], 0
    for s, e, tag in row['spans']:
        surf = row['text'][s:e]
        m = re.compile(r'(?<![\w-])' + re.escape(surf) + r'(?!\w)' if surf[0].isalnum() or surf[0] == '-' else
                       re.escape(surf), re.I).search(text, pos)
        if not m:
            return None
        spans.append([m.start(), m.end(), tag])
        pos = m.end()
    return dict(row, text=text, spans=spans, rephrased=True)


def rephrase(rows, frac, llm, seed=0):
    """Replace a `frac` share of rows by an LLM rephrasing (llm(text, lang) -> text), kept only when reproject holds."""
    rng, out = random.Random(seed), []
    pick = set(rng.sample(range(len(rows)), int(round(frac * len(rows)))))
    for i, r in enumerate(rows):
        new = reproject(r, llm(r['text'], r['lang']).strip()) if i in pick else None
        out.append(new or r)
    return out


def ollama_rephraser(model='qwen3:4b-instruct', host='http://127.0.0.1:11434'):
    import urllib.request
    names = {'en': 'English', 'vi': 'Vietnamese', 'ko': 'Korean'}

    def llm(text, lang):
        prompt = (f'Rephrase this spoken {names[lang]} command to a ground robot the way another person might say it. '
                  'Keep its meaning, keep every object, colour and number exactly as written, same language. '
                  f'Answer with the sentence only.\n\n{text}')
        body = json.dumps({'model': model, 'prompt': prompt, 'stream': False, 'think': False,
                           'options': {'temperature': .8}}).encode()
        req = urllib.request.Request(host + '/api/generate', data=body, headers={'Content-Type': 'application/json'})
        with urllib.request.urlopen(req, timeout=120) as r:
            return json.loads(r.read())['response'].strip().strip('"')
    return llm


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument('--n', type=int, default=22000)
    ap.add_argument('--val', type=int, default=2000)
    ap.add_argument('--seed', type=int, default=0)
    ap.add_argument('--out', required=True)
    ap.add_argument('--rephrase', type=float, default=0., help='share of rows rephrased by the local LLM')
    a = ap.parse_args()
    rows = generate(a.n, a.seed)
    if a.rephrase:
        human = _human()
        rows = [r for r in rephrase(rows, a.rephrase, ollama_rephraser(), a.seed) if norm(r['text']) not in human]
    out = Path(a.out)
    out.mkdir(parents=True, exist_ok=True)
    for name, part in (('train', rows[:-a.val]), ('val', rows[-a.val:])):
        with open(out / f'{name}.jsonl', 'w', encoding='utf-8') as f:
            for r in part:
                f.write(json.dumps(r, ensure_ascii=False) + '\n')
    print(f'{len(rows) - a.val} train, {a.val} val -> {out}')


if __name__ == '__main__':
    main()
