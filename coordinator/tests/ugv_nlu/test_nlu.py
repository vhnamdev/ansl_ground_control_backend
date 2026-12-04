# Ported from multi_agent_ugv/ugv_ws/src/ugv_coordinator/test/test_nlu.py, copied 2026-11-30; imports retargeted to orgcs_coordinator.ugv_nlu.
"""Unified NLU runtime assembler (plan 2026-11-20 Task 4)."""
import unittest

from orgcs_coordinator.ugv_nlu.nlu import assemble_nlu, parse_number

TH = dict(kind=.9, dir=.9, act=.8, span=.6)
ACTS0 = dict(find=0., go_to=0., go_to_object=0., explore=0., list=0., distance=0.)


def pred(kind, text='x', kind_p=.99, dir='none', dir_p=.99, acts=None, spans=()):
    return dict(text=text, kind=kind, kind_p=kind_p, dir=dir, dir_p=dir_p, acts=dict(ACTS0, **(acts or {})),
                spans=[dict(tag=t, text=s, start=max(text.find(s), 0), end=max(text.find(s), 0) + len(s), p=p)
                       for t, s, p in spans])


class Drive(unittest.TestCase):
    def test_left(self):
        self.assertEqual(assemble_nlu(pred('drive', dir='left'), 'en', (), TH), ('call', {'tool': 'drive', 'direction': 'left'}))

    def test_number_digits_and_words(self):
        self.assertEqual(assemble_nlu(pred('drive', dir='reverse', spans=[('DIST', '2', .9)]), 'en', (), TH)[1],
                         {'tool': 'drive', 'direction': 'reverse', 'distance_m': 2.})
        self.assertEqual(assemble_nlu(pred('drive', dir='reverse', spans=[('DIST', 'hai', .9)]), 'vi', (), TH)[1]['distance_m'], 2.)
        self.assertEqual(assemble_nlu(pred('drive', dir='left', spans=[('DUR', '삼', .9)]), 'ko', (), TH)[1]['duration_s'], 3.)
        self.assertEqual(assemble_nlu(pred('drive', dir='faster', spans=[('SPEED', '0,3', .9)]), 'vi', (), TH)[1]['speed_mps'], .3)

    def test_unparsable_number_asks_back(self):
        self.assertEqual(assemble_nlu(pred('drive', dir='forward', spans=[('DIST', 'a few', .9)]), 'en', (), TH), ('clarify', 'number'))

    def test_low_direction_confidence_asks_back(self):
        self.assertEqual(assemble_nlu(pred('drive', dir='left', dir_p=.6), 'en', (), TH)[0], 'clarify')


class Kinds(unittest.TestCase):
    def test_low_kind_confidence_and_empty_text_ask_back(self):
        self.assertEqual(assemble_nlu(pred('drive', dir='left', kind_p=.5), 'en', (), TH)[0], 'clarify')
        self.assertEqual(assemble_nlu(pred('plan', text='   '), 'en', (), TH)[0], 'clarify')

    def test_stop_is_executed_even_with_other_acts(self):
        self.assertEqual(assemble_nlu(pred('stop', kind_p=.7, acts=dict(find=.9)), 'en', (), TH), ('call', {'tool': 'stop'}))

    def test_refuse_yes_no_clarify(self):
        for k in ('refuse', 'yes', 'no', 'clarify'):
            self.assertEqual(assemble_nlu(pred(k), 'en', (), TH), (k, None))

    def test_find_matches_command_model_assembler(self):
        out = assemble_nlu(pred('plan', text='find the red car', acts=dict(find=.99),
                                spans=[('COLOR', 'red', .9), ('LABEL', 'car', .9)]), 'en', (), TH)
        self.assertEqual(out[0], 'call')
        self.assertEqual(out[1]['tasks'][0], dict(id='a', tool='find', label='car', color='red'))


class Numbers(unittest.TestCase):
    def test_parse_number(self):
        self.assertEqual([parse_number(t, l) for t, l in (('2', 'en'), ('1.5', 'en'), ('two', 'en'), ('mười', 'vi'),
                                                          ('두', 'ko'), ('오', 'ko'), ('x', 'en'))],
                         [2., 1.5, 2., 10., 2., 5., None])


if __name__ == '__main__':
    unittest.main()


class V2(unittest.TestCase):
    ACTIVE = [dict(id='3a', tool='find', status='running', label='car', color='red'),
              dict(id='3b', tool='explore', status='running'), dict(id='3c', tool='go_to', status='running')]

    def test_cancel_by_activity(self):
        self.assertEqual(assemble_nlu(pred('cancel', acts=dict(explore=.99)), 'en', self.ACTIVE, TH),
                         ('call', {'tool': 'cancel', 'task': '3b'}))
        self.assertEqual(assemble_nlu(pred('cancel', acts=dict(go_to=.99)), 'en', self.ACTIVE, TH)[1]['task'], '3c')

    def test_cancel_by_activity_needs_one_match(self):
        two = self.ACTIVE + [dict(id='3d', tool='explore', status='running')]
        self.assertEqual(assemble_nlu(pred('cancel', acts=dict(explore=.99)), 'en', two, TH)[0], 'clarify')
        self.assertEqual(assemble_nlu(pred('cancel', acts=dict(explore=.99, go_to=.99)), 'en', self.ACTIVE, TH)[0],
                         'clarify')

    def test_cancel_by_object_still_works(self):
        out = assemble_nlu(pred('cancel', text='cancel the red car', spans=[('COLOR', 'red', .9), ('LABEL', 'car', .9)]),
                           'en', self.ACTIVE, TH)
        self.assertEqual(out, ('call', {'tool': 'cancel', 'task': '3a'}))

    def test_person_words(self):
        for word, lang in (('anyone', 'en'), ('ai', 'vi'), ('누가', 'ko')):
            out = assemble_nlu(pred('plan', text=f'find {word}', acts=dict(find=.99), spans=[('LABEL', word, .9)]),
                               lang, (), TH)
            self.assertEqual(out[1]['tasks'][0]['label'], 'person', word)
