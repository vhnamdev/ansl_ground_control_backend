import json
import os
import unittest
from pathlib import Path

from orgcs_coordinator.config import Config
from orgcs_coordinator.interpreter import Interpreter
from orgcs_coordinator.team import parser as tp
from orgcs_coordinator.team.model import Ctx, Robot
from orgcs_coordinator.team.nlu_assemble import assemble
from tests.test_team import AREA, DET, TEAM
from training.team import generate as gen
from training.team.labels import ACTS, KINDS, SPAN_TAGS

CTX = Ctx([Robot(r['robot_id'], r['vehicle_type'], r['role']) for r in TEAM], DET, AREA, 'en')


def pred(text, kind='task', acts=(), spans=(), kp=.99, ap=.99, sp=.99):
    """spans: [(tag, text)] located left to right in `text`."""
    out, pos = [], 0
    for tag, seg in spans:
        s = text.index(seg, pos)
        out.append(dict(tag=tag, text=seg, start=s, end=s + len(seg), p=sp))
        pos = s + len(seg)
    return dict(text=text, kind=kind, kind_p=kp, acts={a: ap for a in acts}, spans=out)


class Generator(unittest.TestCase):
    def test_span_alignment(self):
        rows = gen.generate(4000, seed=3)
        tags = set()
        for r in rows:
            self.assertIn(r['kind'], KINDS)
            self.assertTrue(set(r['acts']) <= set(ACTS), r)
            last = 0
            for s, e, t in sorted(r['spans']):
                seg = r['text'][s:e]
                self.assertTrue(0 <= s < e <= len(r['text']) and s >= last, r)
                self.assertEqual(seg, seg.strip(), r)
                self.assertIn(t, SPAN_TAGS)
                tags.add(t)
                last = e
        self.assertEqual(tags, set(SPAN_TAGS))

    def test_tag_texts_come_from_the_vocabularies(self):
        for r in gen.generate(1500, seed=4):
            for s, e, t in r['spans']:
                seg = gen.plain(r['text'][s:e]).lower()
                if t == 'LAT' or t == 'LON':
                    float(seg)
                if t == 'TEAM':
                    self.assertTrue(any(gen.plain(w).lower() in seg or seg in gen.plain(w).lower()
                                        for lg in gen.TEAM.values() for w in lg), seg)

    def test_decorate_keeps_offsets(self):
        import random
        rng = random.Random(1)
        row = dict(text='drone quet khu nay', spans=[[0, 5, 'TYPE'], [11, 18, 'AREA']], kind='task', acts=['scout_area'])
        out = gen.decorate(dict(row), rng, 'vi')
        for s, e, t in out['spans']:
            self.assertIn(gen.plain(out['text'][s:e]).lower(), ('drone', 'khu nay'))

    def test_sealed_rows_are_skipped(self):
        sealed = gen.sealed_texts()
        self.assertGreater(len(sealed), 100)
        self.assertFalse(any(gen.norm(r['text']) in sealed for r in gen.generate(3000, seed=5)))

    def test_sealed_file_hash_recorded(self):
        import hashlib
        d = Path(gen.SEALED)
        h = hashlib.sha256((d / 'team_test_v1.jsonl').read_bytes()).hexdigest()
        if 'NOT SEALED' not in (d / 'SEALED.md').read_text():
            self.assertIn(h, (d / 'SEALED.md').read_text())


class Assembler(unittest.TestCase):
    def test_scout(self):
        r = assemble(pred('drone scout this area', acts=['scout_area'], spans=[('TYPE', 'drone'), ('AREA', 'this area')]), CTX)
        self.assertEqual((r.outcome, r.tasks[0]['tool'], r.tasks[0]['robot_id']), ('call', 'scout_area', 'uav-001'))

    def test_go_to_coordinates(self):
        r = assemble(pred('send the car to 10.5, 106.5', acts=['go_to'], spans=[
            ('TYPE', 'car'), ('LAT', '10.5'), ('LON', '106.5')]), CTX)
        self.assertEqual(r.tasks[0]['args'], {'target': 'point:10.5,106.5'})

    def test_multi_act_chain(self):
        t = 'drone quet khu nay roi cho xe toi nan nhan'
        r = assemble(pred(t, acts=['scout_area', 'go_to'], spans=[
            ('TYPE', 'drone'), ('AREA', 'khu nay'), ('TYPE', 'xe'), ('TARGET', 'nan nhan')]), CTX)
        self.assertEqual([(x['tool'], x['robot_id'], x['after']) for x in r.tasks],
                         [('scout_area', 'uav-001', []), ('go_to', 'ugv-001', ['a'])])

    def test_multi_act_korean_connector(self):
        t = '드론이 이 구역을 정찰하고 무인차는 피해자한테 가'
        r = assemble(pred(t, acts=['scout_area', 'go_to'], spans=[
            ('TYPE', '드론'), ('AREA', '이 구역'), ('TYPE', '무인차'), ('TARGET', '피해자')]), CTX)
        self.assertEqual([x['tool'] for x in r.tasks], ['scout_area', 'go_to'])

    def test_validators_still_apply(self):
        r = assemble(pred('uav-009 hold position', acts=['hold'], spans=[('ROBOT', 'uav-009')]), CTX)
        self.assertEqual(r.outcome, 'refuse')
        r = assemble(pred('ugv-001 scout this area', acts=['scout_area'], spans=[('ROBOT', 'ugv-001'), ('AREA', 'this area')]), CTX)
        self.assertEqual(r.outcome, 'refuse')           # not_allowed: only a UAV scouts

    def test_low_confidence_and_clarify_are_none(self):
        self.assertIsNone(assemble(pred('x', acts=['hold'], kp=.4), CTX))
        self.assertIsNone(assemble(pred('hold', acts=['hold'], ap=.3), CTX))
        self.assertIsNone(assemble(pred('hold drone', acts=['hold'], spans=[('TYPE', 'drone')], sp=.2), CTX))
        self.assertIsNone(assemble(pred('go', kind='clarify'), CTX))
        self.assertIsNone(assemble(pred('scout area B', acts=['scout_area'], spans=[('AREA', 'area B')]), CTX))
        self.assertIsNone(assemble(pred('a then b', acts=['hold', 'go_to']), CTX))     # no clause carries an act

    def test_stop_from_stop_min(self):
        r = assemble(pred('halt', kind='stop', kp=.55), CTX)
        self.assertEqual((r.outcome, r.tasks[0]['tool']), ('stop', 'stop'))
        self.assertIsNone(assemble(pred('halt', kind='stop', kp=.3), CTX))

    def test_yes_no_cancel_need_pending(self):
        self.assertEqual(assemble(pred('ok', kind='yes'), CTX, pending=True).outcome, 'yes')
        self.assertEqual(assemble(pred('don\'t', kind='cancel'), CTX, pending=True).outcome, 'no')
        self.assertEqual(assemble(pred('ok', kind='yes'), CTX, pending=False).outcome, 'refuse')

    def test_skill_and_status(self):
        r = assemble(pred('recall everyone', kind='skill', acts=['recall'], spans=[('TEAM', 'everyone')]), CTX)
        self.assertEqual((r.skill, len(r.tasks)), ('recall', 3))
        self.assertEqual(assemble(pred('status of uav-001', kind='status', spans=[('ROBOT', 'uav-001')]), CTX).tasks[0]['robot_id'], 'uav-001')


class FakeNlu:
    def __init__(self, p):
        self.p, self.calls = p, 0

    def predict(self, text):
        self.calls += 1
        return dict(self.p, text=text)


def ask(text, model=None, **kw):
    return Interpreter(Config(), team_nlu=model).interpret(dict(text=text, team=TEAM, area=AREA, detections=DET, **kw))


class Wiring(unittest.TestCase):
    def test_stop_rule_first(self):
        m = FakeNlu(pred('x'))
        self.assertEqual(ask('stop', m)['source'], 'stop_rule')
        self.assertEqual(m.calls, 0)

    def test_sure_parser_wins_without_asking_the_model(self):
        m = FakeNlu(pred('x', kind='refuse'))
        r = ask('uav-001 hold position', m)
        self.assertEqual((r['source'], r['tasks'][0]['tool']), ('parser', 'hold'))
        self.assertEqual(m.calls, 0)

    def test_unsure_sentence_goes_to_the_model(self):
        t = 'drone scout this area then send the car to det-1'
        self.assertEqual(ask(t)['source'], 'parser')                 # no model: the rules answer as before
        m = FakeNlu(pred(t, acts=['scout_area', 'go_to'], spans=[
            ('TYPE', 'drone'), ('AREA', 'this area'), ('TYPE', 'car'), ('TARGET', 'det-1')]))
        r = ask(t, m)
        self.assertEqual((r['source'], r['outcome'], [x['tool'] for x in r['tasks']]), ('nlu', 'call', ['scout_area', 'go_to']))

    def test_model_low_confidence_clarifies(self):
        t = "don't send the car"
        r = ask(t, FakeNlu(pred(t, kind='task', kp=.3)))
        self.assertEqual((r['outcome'], r['tasks']), ('clarify', []))

    def test_model_cancel_with_pending(self):
        t = "don't send the car"
        self.assertEqual(ask(t, FakeNlu(pred(t, kind='cancel')), pending=True)['outcome'], 'no')

    def test_model_failure_is_not_fatal(self):
        class Boom:
            def predict(self, t):
                raise RuntimeError('x')
        self.assertEqual(ask("don't send the car", Boom())['outcome'], 'clarify')

    def test_parser_sure(self):
        for t, ok in (('uav-001 hold', True), ('scout then go to det-1', False), ("don't send the car to det-1", False),
                      ('xe đừng tới nạn nhân', False), ('drone scout the area', True)):
            self.assertEqual(tp.sure(t, None), ok, t)

    def test_unset_env_means_off(self):
        self.assertEqual(Config.from_env({}).team_nlu_model, '')
        self.assertEqual(Config.from_env({'ORGCS_COORD_TEAM_NLU_MODEL': '/x'}).team_nlu_model, '/x')


MODEL = os.environ.get('ORGCS_COORD_TEAM_NLU_MODEL') or str(Path.home() / '.local/state/orgcs-coordinator/models/team_nlu_v1')


@unittest.skipUnless((Path(MODEL) / 'model.xml').exists(), 'trained team NLU not present')
class RealModel(unittest.TestCase):
    def test_loads_and_predicts(self):
        try:
            from orgcs_coordinator.team.nlu_model import TeamNlu
            m = TeamNlu(MODEL)
        except ImportError:
            self.skipTest('openvino / tokenizers not installed')
        p = m.predict('drone quét khu này rồi cho xe tới nạn nhân')
        self.assertEqual(p['kind'], 'task')
        self.assertGreater(p['acts']['scout_area'], .5)
        r = Interpreter(Config(), team_nlu=m).interpret(dict(
            text='drone quét khu này rồi cho xe tới nạn nhân', team=TEAM, area=AREA, detections=DET))
        self.assertEqual((r['source'], r['outcome']), ('nlu', 'call'))


class UnknownRobotWord(unittest.TestCase):
    def test_named_but_unknown_robot_is_not_widened(self):
        from orgcs_coordinator.team import nlu_assemble as na
        ctx = Ctx([Robot('uav-001', 'uav', 'scout'), Robot('quadruped-001', 'quadruped', 'approach')],
                  [{'id': 'victim-1', 'lat': 21.0, 'lon': 105.0, 'label': 'person'}], [], 'vi')
        spans = [{'tag': 'TYPE', 'text': 'chó máy'}, {'tag': 'TARGET', 'text': 'victim-1'}]
        self.assertIsNone(na._intent('go_to', spans, ctx))
