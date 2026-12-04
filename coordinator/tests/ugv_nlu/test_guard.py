# Ported from multi_agent_ugv/ugv_ws/src/ugv_coordinator/test/test_guard.py, copied 2026-11-30; imports retargeted to orgcs_coordinator.ugv_nlu.
"""Post-LLM guard: when the LLM answers a clear command with no tool call (a false refusal, or text only), a fixed
rule recovers the command. Cases come from the held-out set's failures (2026-11-16)."""
import unittest
from orgcs_coordinator.ugv_nlu.guard import recover
from ._rig import Rig

ACTIVE = [{'id': '1a', 'tool': 'find', 'status': 'running', 'label': 'car', 'color': 'red'},
          {'id': '1b', 'tool': 'find', 'status': 'running', 'label': 'person', 'color': 'black'}]
F = lambda i, l, c='': dict(id=i, tool='find', label=l, color=c)          # noqa: E731


def tasks(call):
    return [{k: v for k, v in t.items()} for t in call['tasks']] if call and call.get('tool') == 'plan' else call


class Finds(unittest.TestCase):
    def test_false_refusals(self):
        self.assertEqual(tasks(recover('could you locate a white car for me', 'en')), [F('a', 'car', 'white')])
        self.assertEqual(tasks(recover('흰색 오토바이를 찾아', 'ko')), [F('a', 'motorcycle', 'white')])
        self.assertEqual(tasks(recover('tìm giúp tôi chiếc xe máy màu đỏ', 'vi')), [F('a', 'motorcycle', 'red')])

    def test_several_targets_keep_their_colours(self):
        self.assertEqual(tasks(recover('look for the person wearing blue and the yellow bus', 'en')),
                         [F('a', 'person', 'blue'), F('b', 'bus', 'yellow')])
        self.assertEqual(tasks(recover('tìm người mặc áo xanh lá với chiếc xe đạp màu đen', 'vi')),
                         [F('a', 'person', 'green'), F('b', 'bicycle', 'black')])
        self.assertEqual(tasks(recover('초록 옷 입은 사람과 검은 자전거를 찾아줘', 'ko')),
                         [F('a', 'person', 'green'), F('b', 'bicycle', 'black')])
        self.assertEqual(tasks(recover('tim xe tai mau den', 'vi')), [F('a', 'truck', 'black')])

    def test_then_go_to_coordinates(self):
        self.assertEqual(tasks(recover('노란 버스를 찾은 후에 2, 2로 돌아와', 'ko')),
                         [F('a', 'bus', 'yellow'), dict(id='b', tool='go_to', x=2., y=2., after=['a'])])
        self.assertEqual(tasks(recover('find a gray motorcycle, then come back to -2, 6', 'en')),
                         [F('a', 'motorcycle', 'gray'), dict(id='b', tool='go_to', x=-2., y=6., after=['a'])])

    def test_vi_sau_do_is_then_not_behind(self):
        self.assertEqual(tasks(recover('tìm xe đỏ sau đó về 0, 0', 'vi')),
                         [F('a', 'car', 'red'), dict(id='b', tool='go_to', x=0., y=0., after=['a'])])

    def test_go_to_it(self):
        self.assertEqual(tasks(recover('find the green truck and go next to it', 'en')),
                         [F('a', 'truck', 'green'), dict(id='b', tool='go_to_object', object='a')])
        self.assertEqual(tasks(recover('tim nguoi mac ao trang roi di toi cho nguoi do', 'vi')),
                         [F('a', 'person', 'white'), dict(id='b', tool='go_to_object', object='a')])

    def test_distance_between_found(self):
        self.assertEqual(tasks(recover('find the person in white and the black car, then tell me how far apart they are',
                                       'en')),
                         [F('a', 'person', 'white'), F('b', 'car', 'black'), dict(id='c', tool='distance', a='a', b='b')])

    def test_unsupported_or_questions_are_left_to_the_llm(self):
        for text, lang in (('find a cat', 'en'), ('tìm con mèo', 'vi'), ('고양이 찾아줘', 'ko'),
                           ('what cars can you find?', 'en'), ('did you find the red car?', 'en'),
                           ('đã tìm thấy xe đỏ chưa', 'vi'), ('빨간 차 찾았어?', 'ko'),
                           ('find the red car and a dog', 'en'), ('hello there', 'en'),
                           ('search for the blue bus near the white truck', 'en'),
                           ('tìm người đứng gần xe tải trắng', 'vi'), ('흰 트럭 옆에 있는 사람을 찾아', 'ko')):
            self.assertIsNone(recover(text, lang), text)


class Distance(unittest.TestCase):
    def test_object_numbers(self):
        self.assertEqual(tasks(recover('khoảng cách từ vật 2 tới vật 3 là bao nhiêu', 'vi')),
                         [dict(id='a', tool='distance', a=2, b=3)])
        self.assertEqual(tasks(recover('2번하고 3번 물체 사이 거리가 얼마야?', 'ko')),
                         [dict(id='a', tool='distance', a=2, b=3)])
        self.assertEqual(tasks(recover('how far apart are objects 2 and 5?', 'en')),
                         [dict(id='a', tool='distance', a=2, b=5)])
        self.assertIsNone(recover('how far is it?', 'en'))


class Cancel(unittest.TestCase):
    def test_cancel_names_one_running_task(self):
        self.assertEqual(recover('bỏ việc tìm xe đỏ đi', 'vi', ACTIVE), {'tool': 'cancel', 'task': '1a'})
        self.assertEqual(recover('never mind the red car', 'en', ACTIVE), {'tool': 'cancel', 'task': '1a'})
        self.assertEqual(recover('사람 찾는 건 그만해', 'ko', ACTIVE), {'tool': 'cancel', 'task': '1b'})
        self.assertEqual(recover('thôi khỏi tìm người nữa', 'vi', ACTIVE), {'tool': 'cancel', 'task': '1b'})

    def test_cancel_needs_exactly_one_match(self):
        two_cars = ACTIVE + [{'id': '2a', 'tool': 'find', 'status': 'running', 'label': 'car', 'color': 'blue'}]
        self.assertIsNone(recover('never mind the car', 'en', two_cars))
        self.assertIsNone(recover('never mind the bus', 'en', ACTIVE))
        self.assertIsNone(recover('never mind the red car', 'en', []))
        done = [dict(ACTIVE[0], status='done')]
        self.assertIsNone(recover('never mind the red car', 'en', done))


class Coordinator(unittest.TestCase):
    def test_false_refusal_becomes_a_plan(self):
        r = Rig('I can only detect cars, trucks, buses, people, bicycles, and motorcycles.\n')
        r.c.user('could you locate a white car for me')
        r.c.join(2.)
        plans = [m for m in r.tasks if m.get('tool') == 'plan']
        self.assertEqual([(t['id'], t['label'], t['color']) for t in plans[0]['tasks']], [('1a', 'car', 'white')])
        self.assertIn('Okay, I will look for the white car.', [s for s, _ in r.said])

    def test_text_only_cancel_is_sent(self):
        r = Rig('Mình đã bỏ việc tìm xe đỏ rồi.\n')
        r.c.set_tasks(ACTIVE)
        r.c.user('bỏ việc tìm xe đỏ đi')
        r.c.join(2.)
        self.assertEqual(r.tasks, [{'tool': 'cancel', 'task': '1a'}])

    def test_no_guard_when_the_llm_sent_a_tool(self):
        r = Rig('[MISSION]\nTOOL: {"tool": "find", "label": "car", "color": "blue"}\n')
        r.c.user('could you locate a white car for me')
        r.c.join(2.)
        self.assertEqual(len(r.tasks), 1)
        self.assertEqual(r.tasks[0]['tasks'][0]['color'], 'blue')

    def test_plain_chat_is_untouched(self):
        r = Rig('Hello! How can I help?\n')
        r.c.user('hello there')
        r.c.join(2.)
        self.assertEqual(r.tasks, [])

    def test_guard_can_be_switched_off(self):
        r = Rig('I can only detect cars.\n')
        r.c.guard = False
        r.c.user('could you locate a white car for me')
        r.c.join(2.)
        self.assertEqual(r.tasks, [])


if __name__ == '__main__':
    unittest.main()
