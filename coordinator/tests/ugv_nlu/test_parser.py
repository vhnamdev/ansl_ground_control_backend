# Ported from multi_agent_ugv/ugv_ws/src/ugv_coordinator/test/test_parser.py, copied 2026-11-30; imports retargeted to orgcs_coordinator.ugv_nlu.
"""Parser-first commands (spec 2026-11-16 onboard section 2A): the guard's rules plus go to x, y, explore, list and
Korean conjunctions. Development cases come from the third set's failures; the fourth set is the test."""
import unittest
from orgcs_coordinator.ugv_nlu.parser import parse
from .test_guard import ACTIVE, F, tasks


def T(**k):
    return k


class GoTo(unittest.TestCase):
    def test_go_to_coordinates_alone(self):
        for text, lang in (('drive to 10, -6', 'en'), ('go to 3.5, 2', 'en'), ('head to position 1, 1', 'en'),
                           ('đi đến điểm 10, -6', 'vi'), ('chạy tới 3.5, 2', 'vi'),
                           ('10, -6으로 가줘', 'ko'), ('3.5, 2로 이동해', 'ko')):
            p = tasks(parse(text, lang))
            self.assertEqual(len(p), 1, text)
            self.assertEqual(p[0]['tool'], 'go_to', text)

    def test_coordinates_values(self):
        self.assertEqual(tasks(parse('drive to 10, -6', 'en')), [T(id='a', tool='go_to', x=10., y=-6.)])

    def test_go_to_with_extra_words_left_to_llm(self):
        self.assertIsNone(parse('drive to 10, -6 and wait for the bus driver', 'en'))
        self.assertIsNone(parse('why did you go to 10, -6?', 'en'))


class ExploreList(unittest.TestCase):
    def test_explore(self):
        for text, lang in (('explore the area', 'en'), ('explore around for a while', 'en'),
                           ('khám phá khu vực', 'vi'), ('주변을 탐색해', 'ko')):
            self.assertEqual(tasks(parse(text, lang)), [T(id='a', tool='explore')], text)

    def test_explore_then_list(self):
        for text, lang in (('explore for a while and tell me what you find', 'en'),
                           ('khám phá một lúc rồi cho mình biết trên bản đồ có gì', 'vi'),
                           ('잠깐 탐색하고 지도에 뭐가 있는지 알려줘', 'ko')):
            self.assertEqual(tasks(parse(text, lang)), [T(id='a', tool='explore'), T(id='b', tool='list', after=['a'])],
                             text)

    def test_list(self):
        for text, lang in (('what is on the map?', 'en'), ("what's on the map", 'en'), ('what have you found so far?', 'en'),
                           ('trên bản đồ có gì', 'vi'), ('liệt kê các vật trên bản đồ', 'vi'),
                           ('지도에 뭐가 있어?', 'ko')):
            self.assertEqual(tasks(parse(text, lang)), [T(id='a', tool='list')], text)

    def test_find_then_list(self):
        self.assertEqual(tasks(parse('find the black truck, then tell me what is on the map', 'en')),
                         [F('a', 'truck', 'black'), T(id='b', tool='list', after=['a'])])


class KoreanConjunction(unittest.TestCase):
    def test_rang(self):
        self.assertEqual(tasks(parse('주황색 오토바이랑 초록 버스를 찾아', 'ko')),
                         [F('a', 'motorcycle', 'orange'), F('b', 'bus', 'green')])


class GuardBehaviourKept(unittest.TestCase):
    def test_guard_cases(self):
        self.assertEqual(tasks(parse('could you locate a white car for me', 'en')), [F('a', 'car', 'white')])
        self.assertEqual(parse('never mind the red car', 'en', ACTIVE), {'tool': 'cancel', 'task': '1a'})

    def test_left_to_the_llm(self):
        for text, lang in (('find a cat', 'en'), ('did you find the red car?', 'en'), ('hello there', 'en'),
                           ('what kinds of objects can you detect?', 'en'), ('bạn nhận ra được những loại vật nào', 'vi'),
                           ('어떤 물체를 인식할 수 있어?', 'ko'), ('search for the blue bus near the white truck', 'en'),
                           ('how is the weather', 'en'), ('explore the cat', 'en'), ('what is the map for?', 'en')):
            self.assertIsNone(parse(text, lang), text)



class ParserFirst(unittest.TestCase):
    """Coordinator: a parsed command is sent at once and never reaches the LLM; anything else goes to the LLM."""

    def rig(self, llm_text='Hello!\n'):
        from ._rig import Rig
        r = Rig(llm_text)
        r.c.parser_first = True
        return r

    def test_parsed_command_skips_the_llm(self):
        r = self.rig()
        r.c.user('find the red car')
        r.c.join(2.)
        self.assertEqual(r.seen, [])                                       # LLM never called
        self.assertEqual([(t['label'], t['color']) for t in r.tasks[0]['tasks']], [('car', 'red')])
        self.assertIn('Okay, I will look for the red car.', [s for s, _ in r.said])
        self.assertIn('[PARSER]', r.c.history[-1]['content'])

    def test_vietnamese_ack(self):
        r = self.rig()
        r.c.user('tìm xe máy màu đỏ')
        r.c.join(2.)
        self.assertEqual(r.seen, [])
        self.assertTrue(any(s.startswith('Được, mình sẽ tìm') for s, _ in r.said))

    def test_question_goes_to_the_llm(self):
        r = self.rig('Not yet.\n')
        r.c.user('did you find the red car?')
        r.c.join(2.)
        self.assertEqual(len(r.seen), 1)
        self.assertEqual(r.tasks, [])

    def test_default_is_llm_first(self):
        from ._rig import Rig
        r = Rig('[MISSION]\nTOOL: {"tool": "find", "label": "car", "color": "red"}\n')
        r.c.user('find the red car')
        r.c.join(2.)
        self.assertEqual(len(r.seen), 1)



class FourthSetMisses(unittest.TestCase):
    """Parser misses found on the fourth set (2026-11-16, after its result was recorded); a fifth set measures the fix."""

    def test_list_phrasings(self):
        for text, lang in (('what is on the map right now?', 'en'), ('list everything you saw', 'en'),
                           ('liệt kê những gì đã thấy', 'vi'), ('지금 지도에 뭐가 있어?', 'ko')):
            self.assertEqual(tasks(parse(text, lang)), [T(id='a', tool='list')], text)

    def test_explore_then_list_everything(self):
        self.assertEqual(tasks(parse('explore the area and then list everything you saw', 'en')),
                         [T(id='a', tool='explore'), T(id='b', tool='list', after=['a'])])

    def test_vi_di_chuyen(self):
        self.assertEqual(tasks(parse('di chuyển tới tọa độ 4, -3', 'vi')), [T(id='a', tool='go_to', x=4., y=-3.)])

    def test_ko_never_mind(self):
        self.assertEqual(parse('빨간 차는 신경 쓰지 마', 'ko', ACTIVE), {'tool': 'cancel', 'task': '1a'})



class WarmUp(unittest.TestCase):
    """The warm-up sends the real system prompt, so the LLM's prompt cache holds it before the first question
    (vehicle 2026-11-16: first LLM answer 37 s with a 'hi' warm-up, 4.7 s for the next one)."""

    def test_warm_up_uses_the_system_prompt(self):
        from unittest import mock
        from orgcs_coordinator.ugv_nlu import llm
        from orgcs_coordinator.ugv_nlu.prompt import SYSTEM
        seen = []
        with mock.patch.object(llm, 'stream_chat', lambda msgs, **k: (seen.append(msgs), iter(()))[1]):
            llm.warm_up('m', 'h', system=True)
        self.assertEqual(seen[0][0], {'role': 'system', 'content': SYSTEM})


if __name__ == '__main__':
    unittest.main()
