# Ported from multi_agent_ugv/ugv_ws/src/ugv_coordinator/test/test_plan.py, copied 2026-11-30; imports retargeted to orgcs_coordinator.ugv_nlu.
"""Plan validation: the LLM proposes a plan of tasks, this checks ids, references, dependencies and limits."""
import unittest
from orgcs_coordinator.ugv_nlu.lang import HANGUL
from orgcs_coordinator.ugv_nlu.plan import MAX_FINDS, plan_summary, validate_plan

ABC = {'tool': 'plan', 'tasks': [{'id': 'a', 'tool': 'find', 'label': 'car', 'color': 'red'},
                                 {'id': 'b', 'tool': 'find', 'label': 'person', 'color': 'black'},
                                 {'id': 'c', 'tool': 'distance', 'a': 'a', 'b': 'b'}]}


def by_id(tasks):
    return {t['id']: t for t in tasks}


class Plans(unittest.TestCase):
    def test_single_tool_is_one_task_plan(self):
        ok, tasks = validate_plan({'tool': 'find', 'label': 'car', 'color': 'red'}, turn=3)
        self.assertTrue(ok, tasks)
        self.assertEqual(len(tasks), 1)
        self.assertEqual((tasks[0]['id'], tasks[0]['tool'], tasks[0]['label'], tasks[0]['color'], tasks[0]['deps']),
                         ('3a', 'find', 'car', 'red', []))

    def test_distance_refs_make_deps(self):
        ok, tasks = validate_plan(ABC)
        self.assertTrue(ok, tasks)
        t = by_id(tasks)
        self.assertEqual(set(t), {'1a', '1b', '1c'})
        self.assertEqual(sorted(t['1c']['deps']), ['1a', '1b'])
        self.assertEqual(t['1c']['refs'], {'a': '1a', 'b': '1b'})
        self.assertEqual(t['1a']['deps'], [])

    def test_numbers_stay_object_ids(self):
        ok, tasks = validate_plan({'tool': 'distance', 'a': 2, 'b': 4})
        self.assertTrue(ok, tasks)
        self.assertEqual((tasks[0]['refs'], tasks[0]['a'], tasks[0]['b'], tasks[0]['deps']), ({}, 2, 4, []))

    def test_after(self):
        ok, tasks = validate_plan({'tool': 'plan', 'tasks': [
            {'id': 'a', 'tool': 'find', 'label': 'car', 'color': 'red'},
            {'id': 'b', 'tool': 'go_to', 'x': 0, 'y': 0, 'after': ['a']}]})
        self.assertTrue(ok, tasks)
        self.assertEqual(by_id(tasks)['1b']['deps'], ['1a'])

    def test_refs_to_active_tasks(self):
        active = [{'id': '1a', 'tool': 'find', 'status': 'running', 'label': 'car', 'color': 'red'}]
        ok, tasks = validate_plan({'tool': 'plan', 'tasks': [
            {'id': 'a', 'tool': 'find', 'label': 'truck', 'color': ''},
            {'id': 'b', 'tool': 'distance', 'a': '1a', 'b': 'a'}]}, active=active, turn=2)
        self.assertTrue(ok, tasks)
        self.assertEqual(sorted(by_id(tasks)['2b']['deps']), ['1a', '2a'])
        self.assertEqual(by_id(tasks)['2b']['refs'], {'a': '1a', 'b': '2a'})

    def test_duplicate_ids_refused(self):
        ok, why = validate_plan({'tool': 'plan', 'tasks': [{'id': 'a', 'tool': 'explore'},
                                                           {'id': 'a', 'tool': 'status'}]})
        self.assertFalse(ok)
        self.assertIn('"a"', why)

    def test_unknown_ref_refused(self):
        ok, why = validate_plan({'tool': 'plan', 'tasks': [{'id': 'c', 'tool': 'distance', 'a': 'a', 'b': 'b'}]})
        self.assertFalse(ok)
        self.assertIn('"a"', why)

    def test_cycle_refused(self):
        ok, why = validate_plan({'tool': 'plan', 'tasks': [{'id': 'a', 'tool': 'explore', 'after': ['b']},
                                                           {'id': 'b', 'tool': 'status', 'after': ['a']}]})
        self.assertFalse(ok)
        self.assertIn('loop', why)

    def test_too_many_finds(self):
        active = [{'id': f'1{c}', 'tool': 'find', 'status': 'running', 'label': 'car', 'color': ''} for c in 'abc']
        ok, why = validate_plan({'tool': 'plan', 'tasks': [{'id': 'a', 'tool': 'find', 'label': 'bus', 'color': ''},
                                                           {'id': 'b', 'tool': 'find', 'label': 'person', 'color': ''}]},
                                active=active, turn=2)
        self.assertFalse(ok)
        self.assertIn(str(MAX_FINDS), why)
        done = [dict(t, status='done') for t in active]           # finished searches do not count
        ok, _ = validate_plan({'tool': 'plan', 'tasks': [{'id': 'a', 'tool': 'find', 'label': 'bus', 'color': ''},
                                                         {'id': 'b', 'tool': 'find', 'label': 'person', 'color': ''}]},
                              active=done, turn=2)
        self.assertTrue(ok)

    def test_field_errors_from_validate(self):
        ok, why = validate_plan({'tool': 'plan', 'tasks': [{'id': 'a', 'tool': 'find', 'label': 'dragon'}]})
        self.assertFalse(ok)
        self.assertIn('dragon', why)

    def test_cancel_unknown(self):
        ok, why = validate_plan({'tool': 'cancel', 'task': '9z'})
        self.assertFalse(ok)
        self.assertIn('9z', why)
        ok, why = validate_plan({'tool': 'cancel', 'task': '9z'}, lang='ko')
        self.assertFalse(ok)
        self.assertTrue(HANGUL.search(why), why)
        ok, tasks = validate_plan({'tool': 'cancel', 'task': '1b'},
                                  active=[{'id': '1b', 'tool': 'find', 'status': 'running'}])
        self.assertEqual((ok, tasks), (True, [{'id': None, 'tool': 'cancel', 'task': '1b'}]))

    def test_stop_passthrough(self):
        self.assertEqual(validate_plan({'tool': 'stop'}), (True, [{'id': None, 'tool': 'stop'}]))

    def test_plan_summary_three_languages(self):
        _, tasks = validate_plan(ABC)
        self.assertEqual(plan_summary(tasks, 'en'),
                         'I will look for the red car and the person in black, then measure the distance between them.')
        self.assertEqual(plan_summary(tasks, 'vi'),
                         'Mình sẽ tìm xe ô tô màu đỏ và người mặc đồ đen, rồi đo khoảng cách giữa chúng.')
        self.assertEqual(plan_summary(tasks, 'ko'), '빨간 자동차와 검은 옷을 입은 사람을 찾은 다음 둘 사이의 거리를 잴게요.')

    def test_plan_summary_find_then_go(self):
        _, tasks = validate_plan({'tool': 'plan', 'tasks': [
            {'id': 'a', 'tool': 'find', 'label': 'truck', 'color': 'blue'},
            {'id': 'b', 'tool': 'go_to', 'x': 0, 'y': 0, 'after': ['a']}]})
        self.assertEqual(plan_summary(tasks, 'en'), 'I will look for the blue truck, then go to (0, 0).')


if __name__ == '__main__':
    unittest.main()


class Benchmark2026_11_15(unittest.TestCase):
    """Defects the decomposition benchmark found (eval/results/decomposition_2026-11-15_baseline.json)."""

    def test_go_to_object_single_keeps_object_id(self):
        ok, tasks = validate_plan({'tool': 'go_to_object', 'id': 3})        # was: 'go_to_object needs an id'
        self.assertTrue(ok, tasks)
        self.assertEqual((tasks[0]['id'], tasks[0]['object']), ('1a', 3))

    def test_go_to_object_in_plan_uses_object(self):
        ok, tasks = validate_plan({'tool': 'plan', 'tasks': [
            {'id': 'a', 'tool': 'find', 'label': 'car', 'color': 'gray'},
            {'id': 'b', 'tool': 'go_to_object', 'object': 'a'}]})            # was: duplicate key "id" in one object
        self.assertTrue(ok, tasks)
        t = by_id(tasks)['1b']
        self.assertEqual((t['object'], t['refs'], t['deps']), ('1a', {'object': '1a'}, ['1a']))

    def test_repeated_running_tasks_are_dropped(self):
        ok, tasks = validate_plan({'tool': 'plan', 'tasks': [          # LLM re-listed the running searches
            {'id': 'a', 'tool': 'find', 'label': 'bus', 'color': ''},
            {'id': 'b', 'tool': 'find', 'label': 'car', 'color': 'red'},
            {'id': 'c', 'tool': 'find', 'label': 'person', 'color': 'black'},
            {'id': 'd', 'tool': 'distance', 'a': 'b', 'b': 'a'}]}, active=ACTIVE, turn=2)
        self.assertTrue(ok, tasks)
        t = by_id(tasks)
        self.assertEqual(set(t), {'2a', '2d'})
        self.assertEqual(t['2d']['refs'], {'a': '1a', 'b': '2a'})

    def test_only_repeats_means_nothing_new(self):
        ok, tasks = validate_plan({'tool': 'find', 'label': 'car', 'color': 'red'}, active=ACTIVE, turn=2)
        self.assertEqual((ok, tasks), (True, []))


ACTIVE = [{'id': '1a', 'tool': 'find', 'status': 'running', 'label': 'car', 'color': 'red'},
          {'id': '1b', 'tool': 'find', 'status': 'running', 'label': 'person', 'color': 'black'}]


class AnyColour(unittest.TestCase):
    def test_any_colour_means_no_colour(self):
        for c in ('any', 'none', 'all', 'Any'):
            ok, tasks = validate_plan({'tool': 'find', 'label': 'bus', 'color': c})
            self.assertTrue(ok, (c, tasks))
            self.assertEqual(tasks[0]['color'], '')
