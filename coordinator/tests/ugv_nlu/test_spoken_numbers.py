# Ported from multi_agent_ugv/ugv_ws/src/ugv_coordinator/test/test_spoken_numbers.py, copied 2026-11-30; imports retargeted to orgcs_coordinator.ugv_nlu.
"""Spoken coordinates must agree across slot parsing, assembly and grounding."""
import unittest
from orgcs_coordinator.ugv_nlu.numbers import parse_number, mentions
from orgcs_coordinator.ugv_nlu.nlu import assemble_nlu
from orgcs_coordinator.ugv_nlu.quantities import grounded_call

CASES = {
 'en': [('eight', 8), ('minus twenty three', -23), ('zero point five', .5),
        ('negative one hundred and six point zero two', -106.02), ('twenty-one', 21)],
 'vi': [('tám', 8), ('âm hai mươi ba', -23), ('không phẩy năm', .5),
        ('một trăm linh sáu phẩy không hai', 106.02), ('hai mươi mốt', 21)],
 'ko': [('팔', 8), ('마이너스 이십삼', -23), ('영 점 오', .5), ('백육점영이', 106.02),
        ('스물한', 21), ('열둘', 12), ('십이', 12)]}

class SpokenNumbers(unittest.TestCase):
    def test_languages_signs_compounds_and_decimals(self):
        for lang, cases in CASES.items():
            for text, expected in cases:
                with self.subTest(lang=lang, text=text):
                    self.assertAlmostEqual(parse_number(text, lang), expected)
                    self.assertEqual(mentions(text), [expected])

    def test_no_partial_parse(self):
        for text in ['eight cars', '1.2.3', 'two three', 'một hai', '일이', '--3', 'nan', '9' * 400]:
            self.assertIsNone(parse_number(text), text)

    def test_coordinates_from_gold_spans_flow_through_grounding(self):
        for lang, cases in CASES.items():
            for span, expected in cases:
                text = f'x {span} y 7'
                pred = dict(text=text, kind='plan', kind_p=1., acts={'go_to': 1.},
                            spans=[dict(tag='X', text=span, p=1.), dict(tag='Y', text='7', p=1.)])
                outcome, call = assemble_nlu(pred, lang)
                self.assertEqual(outcome, 'call', (text, call))
                self.assertEqual(call['tasks'][0]['x'], expected)
                self.assertEqual(grounded_call(call, text), call)

    def test_digit_sign_and_decimal_comma(self):
        for text, expected in [('−8', -8), ('âm 8', -8), ('마이너스 8', -8), ('1,5', 1.5)]:
            self.assertEqual(parse_number(text), expected)
            self.assertEqual(mentions(text), [expected])

    def test_multiplicity_and_missing_coordinates_are_not_invented(self):
        with self.assertRaises(ValueError):
            grounded_call(dict(tool='go_to', x=8, y=8), 'go to x eight')
        self.assertEqual(mentions('x -2.5, y 7'), [-2.5, 7])
        self.assertEqual(mentions('x 팔, y 이'), [8, 2])
        self.assertEqual(mentions('x 삼으로 가'), [3])

    def test_vietnamese_context_words_are_not_numbers(self):
        self.assertEqual(mentions('Tôi ra lệnh cho xe rẽ trái bây giờ'), [])
        self.assertEqual(mentions('từ đây đi thẳng'), [])
        self.assertEqual(mentions('tăng tốc lên 0.3 mét một giây'), [.3])
        self.assertEqual(mentions('đi thẳng trong một giây'), [1.])
        self.assertEqual(mentions('Bạn có thể rẽ trái giúp tôi không?'), [])
        self.assertEqual(mentions('không rẽ trái mà rẽ phải'), [])
        self.assertEqual(mentions('x không, y hai'), [0., 2.])
        self.assertEqual(mentions('đi tới không và hai'), [0., 2.])

    def test_korean_demonstrative_is_not_a_coordinate(self):
        self.assertEqual(mentions('이 로봇이 앞으로 가'), [])
        self.assertEqual(mentions('x 이, y 팔'), [2., 8.])
        self.assertEqual(mentions('이 미터 앞으로 가'), [2.])
