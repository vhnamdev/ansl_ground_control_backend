# Ported from multi_agent_ugv/ugv_ws/src/ugv_coordinator/test/test_cmd_assemble.py, copied 2026-11-30; imports retargeted to orgcs_coordinator.ugv_nlu.
"""Command model assembler (spec 2026-11-16 trained command model, 3B): predictions -> tool call, refuse or unsure.
Hand-written predictions, no model."""
import unittest

from orgcs_coordinator.ugv_nlu.cmd_assemble import assemble
from orgcs_coordinator.ugv_nlu.plan import validate_plan

ACTS = ('find', 'go_to', 'go_to_object', 'explore', 'list', 'distance')


def P(text, kind='plan', acts=(), spans=(), kind_p=.99, act_p=None, span_p=.95):
    """spans: (tag, surface) in order of appearance; offsets found in text."""
    out, pos = [], 0
    for tag, s in spans:
        i = text.index(s, pos)
        out.append(dict(tag=tag, text=s, start=i, end=i + len(s), p=span_p))
        pos = i + len(s)
    probs = {a: (.99 if a in acts else .01) for a in ACTS}
    probs.update(act_p or {})
    return dict(text=text, kind=kind, kind_p=kind_p, acts=probs, spans=out)


def tasks(r):
    outcome, call = r
    assert outcome == 'call', r
    return call['tasks']


class Shapes(unittest.TestCase):
    def test_single_find_en_vi_ko(self):
        for text, lang, sp in (('find the red car', 'en', [('COLOR', 'red'), ('LABEL', 'car')]),
                               ('tìm xe máy màu đỏ', 'vi', [('LABEL', 'xe máy'), ('COLOR', 'đỏ')]),
                               ('빨간 차를 찾아줘', 'ko', [('COLOR', '빨간'), ('LABEL', '차를')])):
            with self.subTest(lang=lang):
                t = tasks(assemble(P(text, acts=['find'], spans=sp), lang))
                self.assertEqual([(x['tool'], x['label'], x['color']) for x in t],
                                 [('find', 'motorcycle' if lang == 'vi' else 'car', 'red')])

    def test_two_finds_in_order(self):
        t = tasks(assemble(P('look for a blue truck and a white bus', acts=['find'],
                             spans=[('COLOR', 'blue'), ('LABEL', 'truck'), ('COLOR', 'white'), ('LABEL', 'bus')])))
        self.assertEqual([(x['id'], x['label'], x['color']) for x in t], [('a', 'truck', 'blue'), ('b', 'bus', 'white')])

    def test_colour_attaches_nearest_label_both_orders(self):
        t = tasks(assemble(P('find the person in yellow and the red car', acts=['find'],
                             spans=[('LABEL', 'person'), ('COLOR', 'yellow'), ('COLOR', 'red'), ('LABEL', 'car')])))
        self.assertEqual([(x['label'], x['color']) for x in t], [('person', 'yellow'), ('car', 'red')])
        t = tasks(assemble(P('tìm xe máy đen và xe tải trắng', acts=['find'],
                             spans=[('LABEL', 'xe máy'), ('COLOR', 'đen'), ('LABEL', 'xe tải'), ('COLOR', 'trắng')]),
                           'vi'))
        self.assertEqual([(x['label'], x['color']) for x in t], [('motorcycle', 'black'), ('truck', 'white')])

    def test_korean_colour_goes_to_the_label_after(self):
        t = tasks(assemble(P('버스랑 빨간 옷을 입은 사람을 찾아줘', acts=['find'],
                             spans=[('LABEL', '버스'), ('COLOR', '빨간'), ('LABEL', '사람')]), 'ko'))
        self.assertEqual([(x['label'], x['color']) for x in t], [('bus', ''), ('person', 'red')])

    def test_english_that_is_colour(self):
        t = tasks(assemble(P('find a bus that is white and the car', acts=['find'],
                             spans=[('LABEL', 'bus'), ('COLOR', 'white'), ('LABEL', 'car')])))
        self.assertEqual([(x['label'], x['color']) for x in t], [('bus', 'white'), ('car', '')])

    def test_landmark_dropped(self):
        t = tasks(assemble(P('find the red car near the bus', acts=['find'],
                             spans=[('COLOR', 'red'), ('LABEL', 'car'), ('LANDMARK', 'bus')])))
        self.assertEqual([(x['label'], x['color']) for x in t], [('car', 'red')])

    def test_find_then_go_to_after_finds(self):
        t = tasks(assemble(P('find the green car, then go back to 0, 0', acts=['find', 'go_to'],
                             spans=[('COLOR', 'green'), ('LABEL', 'car'), ('X', '0'), ('Y', '0')])))
        self.assertEqual(t[1], dict(id='b', tool='go_to', x=0., y=0., after=['a']))

    def test_explore_then_list(self):
        t = tasks(assemble(P('explore for a while and tell me what you find', acts=['explore', 'list'])))
        self.assertEqual(t, [dict(id='a', tool='explore'), dict(id='b', tool='list', after=['a'])])

    def test_find_then_go_to_object(self):
        t = tasks(assemble(P('find the silver car and then drive to it', acts=['find', 'go_to_object'],
                             spans=[('COLOR', 'silver'), ('LABEL', 'car')])))
        self.assertEqual(t[0]['color'], 'gray')
        self.assertEqual(t[1], dict(id='b', tool='go_to_object', object='a'))

    def test_distance_two_finds(self):
        t = tasks(assemble(P('find the red car and the person in black, then measure the distance between them',
                             acts=['find', 'distance'],
                             spans=[('COLOR', 'red'), ('LABEL', 'car'), ('LABEL', 'person'), ('COLOR', 'black')])))
        self.assertEqual(t[2], dict(id='c', tool='distance', a='a', b='b'))

    def test_distance_two_obj_numbers(self):
        t = tasks(assemble(P('how far apart are objects 2 and 5?', acts=['distance'], spans=[('OBJ', '2'), ('OBJ', '5')])))
        self.assertEqual(t, [dict(id='a', tool='distance', a=2, b=5)])

    def test_go_to_object_number(self):
        t = tasks(assemble(P('go to object 3', acts=['go_to_object'], spans=[('OBJ', '3')])))
        self.assertEqual(t, [dict(id='a', tool='go_to_object', object=3)])

    def test_cancel_matches_active(self):
        active = [dict(id='1a', tool='find', status='running', label='truck', color='white'),
                  dict(id='1b', tool='find', status='running', label='bicycle', color='blue')]
        r = assemble(P('forget about the blue bicycle', kind='cancel', spans=[('COLOR', 'blue'), ('LABEL', 'bicycle')]),
                     'en', active)
        self.assertEqual(r, ('call', {'tool': 'cancel', 'task': '1b'}))
        self.assertEqual(assemble(P('forget it', kind='cancel'), 'en', active)[0], 'unsure')

    def test_stop_and_status(self):
        self.assertEqual(assemble(P('stop', kind='stop')), ('call', {'tool': 'stop'}))
        self.assertEqual(assemble(P('how are you doing?', kind='status')),
                         ('call', {'tool': 'plan', 'tasks': [{'id': 'a', 'tool': 'status'}]}))

    def test_refuse_kind(self):
        self.assertEqual(assemble(P('tell me a joke', kind='refuse')), ('refuse', None))

    def test_output_passes_validate_plan(self):
        for p in (P('find the green car, then go back to 0, 0', acts=['find', 'go_to'],
                    spans=[('COLOR', 'green'), ('LABEL', 'car'), ('X', '0'), ('Y', '0')]),
                  P('find the red car and the person in black, then measure the distance between them',
                    acts=['find', 'distance'],
                    spans=[('COLOR', 'red'), ('LABEL', 'car'), ('LABEL', 'person'), ('COLOR', 'black')])):
            ok, res = validate_plan(assemble(p)[1])
            self.assertTrue(ok, res)


class Unsure(unittest.TestCase):
    def test_low_kind_p(self):
        self.assertEqual(assemble(P('find the red car', acts=['find'], kind_p=.6,
                                    spans=[('COLOR', 'red'), ('LABEL', 'car')]))[0], 'unsure')

    def test_go_to_without_xy(self):
        self.assertEqual(assemble(P('find the car then go there', acts=['find', 'go_to'],
                                    spans=[('LABEL', 'car')]))[0], 'unsure')

    def test_spans_without_act(self):
        self.assertEqual(assemble(P('the red car at 5, 3', acts=['find'],
                                    spans=[('COLOR', 'red'), ('LABEL', 'car'), ('X', '5'), ('Y', '3')]))[0], 'unsure')

    def test_act_below_threshold(self):
        self.assertEqual(assemble(P('find the car and list', acts=['find'], act_p={'list': .5},
                                    spans=[('LABEL', 'car')]))[0], 'unsure')

    def test_low_span_p(self):
        self.assertEqual(assemble(P('find the red car', acts=['find'], span_p=.3,
                                    spans=[('COLOR', 'red'), ('LABEL', 'car')]))[0], 'unsure')

    def test_too_many_finds(self):
        text = 'find a car, a bus, a truck, a bike and a person'
        self.assertEqual(assemble(P(text, acts=['find'], spans=[('LABEL', w) for w in
                                                                ('car', 'bus', 'truck', 'bike', 'person')]))[0],
                         'unsure')

    def test_plan_without_acts(self):
        self.assertEqual(assemble(P('hmm the car', spans=[('LABEL', 'car')]))[0], 'unsure')


class ReviewFocus(unittest.TestCase):
    def test_punctuated_span_text(self):
        t = tasks(assemble(P('Find a red car.', acts=['find'], spans=[('COLOR', 'red'), ('LABEL', 'car.')])))
        self.assertEqual((t[0]['label'], t[0]['color']), ('car', 'red'))

    def test_spoken_numbers(self):
        for text, x, y, lang in (('find the bus then go to minus 6, 2', 'minus 6', '2', 'en'),
                                 ('find the bus then go to -6, 2.5', '-6', '2.5', 'en'),
                                 ('tìm xe buýt rồi đi đến âm 6, 2', 'âm 6', '2', 'vi'),
                                 ('버스를 찾고 마이너스 6, 2로 가', '마이너스 6', '2', 'ko')):
            with self.subTest(text=text):
                label = {'en': 'bus', 'vi': 'xe buýt', 'ko': '버스를'}[lang]
                t = tasks(assemble(P(text, acts=['find', 'go_to'], spans=[('LABEL', label), ('X', x), ('Y', y)]),
                                   lang))
                self.assertEqual((t[1]['x'], t[1]['y']), (-6., float(y)))

    def test_unaccented_vietnamese(self):
        t = tasks(assemble(P('tim xe ban tai mau xanh duong va nguoi di bo', acts=['find'],
                             spans=[('LABEL', 'xe ban tai'), ('COLOR', 'xanh duong'), ('LABEL', 'nguoi di bo')]), 'vi'))
        self.assertEqual([(x['label'], x['color']) for x in t], [('truck', 'blue'), ('person', '')])

    def test_person_referents(self):
        for text, word, lang in (('my friend wears red, find her', 'friend', 'en'),
                                 ('cô ấy mặc áo đỏ, tìm cô ấy', 'cô ấy', 'vi'), ('빨간 옷 입은 친구 찾아줘', '친구', 'ko')):
            with self.subTest(lang=lang):
                t = tasks(assemble(P(text, acts=['find'], spans=[('LABEL', word)]), lang))
                self.assertEqual(t[0]['label'], 'person')

    def test_unknown_colour_kept_for_validation_to_refuse(self):
        t = tasks(assemble(P('find the pink truck', acts=['find'], spans=[('COLOR', 'pink'), ('LABEL', 'truck')])))
        self.assertEqual(t[0]['color'], 'pink')
        self.assertFalse(validate_plan({'tool': 'plan', 'tasks': t})[0])

    def test_colour_without_label(self):
        t = tasks(assemble(P('find something red', acts=['find'], spans=[('COLOR', 'red')])))
        self.assertEqual(t, [dict(id='a', tool='find', label='', color='red')])
        self.assertTrue(validate_plan({'tool': 'plan', 'tasks': t})[0])

    def test_unknown_object_kept_for_validation_to_refuse(self):
        t = tasks(assemble(P('find a dog', acts=['find'], spans=[('LABEL', 'dog')])))
        self.assertEqual(t[0]['label'], 'dog')
        self.assertFalse(validate_plan({'tool': 'plan', 'tasks': t})[0])


if __name__ == '__main__':
    unittest.main()
