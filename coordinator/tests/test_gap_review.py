"""Gap review: a self-driving UGV that reports `decide` with its own open gaps; the local LLM picks one or sends it home."""
import json
import unittest
from types import SimpleNamespace

from orgcs_coordinator import onboard
from orgcs_coordinator.harness.registry import PROPOSE
from orgcs_coordinator.harness.tools import REGISTRY
from tests.v2_rig import harness, robot

GAPS = [dict(id='g1', x=1.0, y=2.0, width_m=0.8, dist_m=2.2, reason='open'),
        dict(id='g2', x=4.0, y=-1.0, width_m=1.1, dist_m=4.1, reason='open')]
RIDS = ('ugv-201', 'ugv-202')


def rig():
    rs = [robot(r, 'ugv', '') for r in RIDS]
    team = [dict(robot_id=r, vehicle_type='ugv', role='') for r in RIDS]
    h, st = harness(rs, team=team)
    return SimpleNamespace(nav_asks={}), h, st


def ev(rid, kind, task='explore', gaps=GAPS, gap_id=''):
    a = dict(kind=kind, reason='x', task_kind=task, map=json.dumps(dict(free_m2=20, frontier_m=1)))
    if gaps is not None:
        a['gaps'] = gaps if isinstance(gaps, str) else json.dumps(gaps)
    if gap_id:
        a['gap_id'] = gap_id
    return dict(robot_id=rid, attributes=a)


class Fake:
    def __init__(self, out=None, exc=None):
        self.out, self.exc, self.calls = out, exc, []

    def __call__(self, messages, schema, timeout=None):
        self.calls.append((messages, schema))
        self.timeouts = getattr(self, 'timeouts', []) + [timeout]
        if self.exc:
            raise self.exc
        return self.out


def tools(h):
    return [(p['tool'], p['robot_id'], p['args']) for p in h.proposals]


class GapReview(unittest.TestCase):
    def test_tool_registered(self):
        t = REGISTRY['check_gap']
        self.assertEqual(t.permission, PROPOSE)
        self.assertTrue(t.motion)

    def test_no_gaps_goes_home_without_llm(self):
        sess, h, _ = rig()
        llm = Fake(dict(action='check_gap', gap='g1', why='x'))
        for gaps in ([], None, 'not json'):
            onboard.answer(sess, h, ev('ugv-201', 'decide', gaps=gaps), 'en', llm)
        self.assertEqual([t[0] for t in tools(h)], ['return_home'] * 3)
        self.assertEqual(llm.calls, [])

    def test_llm_none_goes_home(self):
        sess, h, _ = rig()
        onboard.answer(sess, h, ev('ugv-201', 'decide'), 'en', None)
        self.assertEqual(tools(h)[0][0], 'return_home')

    def test_picks_gap(self):
        sess, h, _ = rig()
        llm = Fake(dict(action='check_gap', gap='g2', why='wide'))
        out, text = onboard.answer(sess, h, ev('ugv-201', 'decide'), 'en', llm)
        self.assertEqual(out, 'call')
        self.assertEqual(tools(h), [('check_gap', 'ugv-201', dict(gap_id='g2', x=4.0, y=-1.0, tol_m=0.2))])
        self.assertEqual(sess.gap_checks['ugv-201'], 1)
        self.assertIn('ugv-201', llm.calls[0][0][-1]['content'])
        self.assertIn('g2', llm.calls[0][0][-1]['content'])

    def test_why_shown_in_chat_and_never_fed_back(self):
        sess, h, _ = rig()
        why = 'wide\nand   open ' + 'x' * 300
        llm = Fake(dict(action='check_gap', gap='g2', why=why))
        out, text = onboard.answer(sess, h, ev('ugv-201', 'decide'), 'en', llm)
        self.assertIn(' AI: wide and open xxx', text)
        self.assertNotIn('\n', text)
        self.assertNotIn('x' * 150, text)
        out, text = onboard.answer(sess, h, ev('ugv-201', 'decide'), 'en', llm)
        self.assertNotIn('wide and open', llm.calls[1][0][-1]['content'])
        self.assertEqual(len(llm.calls[1][0]), 1)
        home = Fake(dict(action='return_home', why='walls closed'))
        out, text = onboard.answer(sess, h, ev('ugv-202', 'decide'), 'ko', home)
        self.assertIn('AI: walls closed', text)
        self.assertEqual(tools(h)[-1][0], 'return_home')
        junk = Fake(dict(action='check_gap', gap='g9', why='bad'))
        out, text = onboard.answer(sess, h, ev('ugv-202', 'decide'), 'en', junk)
        self.assertNotIn('bad', text)

    def test_review_uses_short_timeout_and_falls_back(self):
        sess, h, _ = rig()
        llm = Fake(dict(action='check_gap', gap='g1', why='x'))
        onboard.answer(sess, h, ev('ugv-201', 'decide'), 'en', llm)
        self.assertEqual(llm.timeouts, [8])
        out, text = onboard.answer(sess, h, ev('ugv-202', 'decide'), 'en', Fake(exc=TimeoutError('timed out')))
        self.assertEqual(tools(h)[-1][0], 'return_home')
        self.assertNotIn('AI:', text)

    def test_bad_answers_go_home(self):
        for llm in (Fake(dict(action='check_gap', gap='g9', why='x')), Fake(exc=RuntimeError('down')),
                    Fake(dict(action='fly')), Fake('junk'), Fake(dict(action='return_home', why='closed'))):
            sess, h, _ = rig()
            onboard.answer(sess, h, ev('ugv-201', 'decide'), 'en', llm)
            self.assertEqual(tools(h)[0][0], 'return_home')
            self.assertEqual(getattr(sess, 'gap_checks', {}).get('ugv-201', 0), 0)

    def test_fourth_decide_goes_home_without_llm(self):
        sess, h, _ = rig()
        llm = Fake(dict(action='check_gap', gap='g1', why='x'))
        for _ in range(3):
            onboard.answer(sess, h, ev('ugv-201', 'decide'), 'en', llm)
        n = len(llm.calls)
        onboard.answer(sess, h, ev('ugv-201', 'decide'), 'en', llm)
        self.assertEqual(len(llm.calls), n)
        self.assertEqual(tools(h)[-1][0], 'return_home')

    def test_done_on_goto_explores_after_gap(self):
        sess, h, _ = rig()
        out, text = onboard.answer(sess, h, ev('ugv-201', 'done', task='goto', gap_id='g2'), 'en')
        self.assertEqual(out, 'call')
        self.assertEqual(tools(h), [('explore', 'ugv-201', dict(after_gap='g2'))])
        self.assertIn('g2', text)

    def test_done_on_goto_without_gap_id_still_explores(self):
        sess, h, _ = rig()
        onboard.answer(sess, h, ev('ugv-201', 'done', task='goto'), 'en')
        self.assertEqual(tools(h), [('explore', 'ugv-201', {})])

    def test_team_finished_when_all_home(self):
        sess, h, st = rig()
        onboard.assign(sess, st, h, 'en')
        out, t1 = onboard.answer(sess, h, ev('ugv-201', 'done', task='return_home'), 'en')
        self.assertNotIn('finished', t1)
        out, t2 = onboard.answer(sess, h, ev('ugv-202', 'done', task='return_home'), 'en')
        self.assertIn('Team exploration finished: all robots are home', t2)
        for lang in ('vi', 'ko'):
            self.assertIn('team_done', onboard.TEXT[lang])

    def test_home_robot_given_new_task_is_not_home(self):
        sess, h, st = rig()
        onboard.assign(sess, st, h, 'en')
        onboard.answer(sess, h, ev('ugv-201', 'done', task='return_home'), 'en')
        onboard.answer(sess, h, ev('ugv-201', 'stuck'), 'en')
        out, t = onboard.answer(sess, h, ev('ugv-202', 'done', task='return_home'), 'en')
        self.assertNotIn('finished', t)

    def test_non_finite_gaps_dropped(self):
        sess, h, _ = rig()
        llm = Fake(dict(action='check_gap', gap='g1', why='x'))
        raw = '[{"id":"g1","x":NaN,"y":1,"width_m":1},{"id":"g2","x":1,"y":1,"width_m":Infinity}]'
        onboard.answer(sess, h, ev('ugv-201', 'decide', gaps=raw), 'en', llm)
        self.assertEqual(llm.calls, [])
        self.assertEqual(tools(h)[0][0], 'return_home')
        bad = [dict(GAPS[0], x=float('inf')), GAPS[1]]
        onboard.answer(sess, h, ev('ugv-201', 'decide', gaps=json.dumps(bad)), 'en', llm)
        p = llm.calls[0][0][-1]['content']
        self.assertNotIn('g1 |', p)
        self.assertIn('g2 |', p)

    def test_team_done_once_per_run(self):
        sess, h, st = rig()
        onboard.assign(sess, st, h, 'en')
        for r in RIDS:
            onboard.answer(sess, h, ev(r, 'done', task='return_home'), 'en')
        out, t = onboard.answer(sess, h, ev('ugv-201', 'done', task='return_home'), 'en')
        self.assertNotIn('finished', t)
        onboard.assign(sess, st, h, 'en')
        for r in RIDS:
            out, t = onboard.answer(sess, h, ev(r, 'done', task='return_home'), 'en')
        self.assertIn('finished', t)

    def test_assign_resets_run(self):
        sess, h, st = rig()
        sess.gap_checks, sess.home = {'ugv-201': 3}, {'ugv-201'}
        onboard.assign(sess, st, h, 'en')
        self.assertEqual(sess.gap_checks, {})
        self.assertEqual(sess.home, set())
        self.assertEqual(sess.explorers, set(RIDS))

    def test_explore_accepts_after_gap(self):
        _, h, _ = rig()
        self.assertTrue(h.call('explore', dict(robot_id='ugv-201', after_gap='g1')).ok)
        self.assertEqual(h.proposals[0]['args'], dict(after_gap='g1'))


if __name__ == '__main__':
    unittest.main()
