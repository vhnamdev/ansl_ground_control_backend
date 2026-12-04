import json
import threading
import unittest
import urllib.request

from orgcs_coordinator.config import Config
from orgcs_coordinator.interpreter import Interpreter
from orgcs_coordinator.server import serve
from orgcs_coordinator.team import skills
from orgcs_coordinator.team.model import Ctx, Robot, resolve_robot
from orgcs_coordinator.team.plan import validate_plan
from orgcs_coordinator.team.tools import Invalid

TEAM = [{'robot_id': 'uav-001', 'vehicle_type': 'uav', 'role': 'scout'},
        {'robot_id': 'ugv-001', 'vehicle_type': 'ugv', 'role': 'supply'},
        {'robot_id': 'qd-001', 'vehicle_type': 'quadruped', 'role': 'approach'}]
AREA = [[10.0, 106.0], [10.0, 106.1], [10.1, 106.1]]
DET = [{'id': 'det-1', 'lat': 10.05, 'lon': 106.05, 'label': 'person'}]
CTX = Ctx([Robot(r['robot_id'], r['vehicle_type'], r['role']) for r in TEAM], DET, AREA, 'en')


def ask(text, llm=None, nlu=None, **kw):
    req = dict(text=text, team=TEAM, area=AREA, detections=DET, **kw)
    return Interpreter(Config(), nlu=nlu, llm=llm).interpret(req)


class Stop(unittest.TestCase):
    def test_three_languages(self):
        for t in ('stop', 'Stop all', 'dừng', 'dừng lại', 'dừng hết', 'dung lai', '멈춰', '정지'):
            r = ask(t)
            self.assertEqual((r['outcome'], r['source']), ('stop', 'stop_rule'), t)
            self.assertEqual(r['tasks'][0]['tool'], 'stop')
            self.assertEqual(r['tasks'][0]['robot_id'], 'all')

    def test_wins_over_llm_and_nlu(self):
        def boom(*a):
            raise AssertionError('must not be called')
        self.assertEqual(ask('stop', llm=boom, nlu=boom)['outcome'], 'stop')


class Skills(unittest.TestCase):
    def test_rescue_expands(self):
        r = ask('giải cứu khu này')
        self.assertEqual((r['outcome'], r['skill'], r['lang']), ('call', 'rescue', 'vi'))
        self.assertEqual([(t['tool'], t['robot_id']) for t in r['tasks']], [('scout_area', 'uav-001')])
        self.assertEqual(r['tasks'][0]['args']['area'], AREA)

    def test_rescue_with_detection(self):
        t = skills.rescue(CTX, AREA, 'det-1')
        self.assertEqual([(x['id'], x['robot_id'], x['after']) for x in t],
                         [('a', 'uav-001', []), ('b', 'ugv-001', ['a']), ('c', 'qd-001', ['a'])])
        validate_plan(t, CTX)

    def test_rescue_needs_area(self):
        r = Interpreter(Config()).interpret(dict(text='rescue', team=TEAM))
        self.assertEqual(r['outcome'], 'clarify')

    def test_recall_and_regroup(self):
        self.assertEqual(len(ask('thu hồi')['tasks']), 3)
        r = ask('regroup at 10.5, 106.5')
        self.assertEqual(sorted(t['robot_id'] for t in r['tasks']), ['qd-001', 'ugv-001'])


class Resolution(unittest.TestCase):
    def test_roles_and_types_three_languages(self):
        for text, want in (('trinh sát', 'uav-001'), ('tiếp tế', 'ugv-001'), ('tiếp cận', 'qd-001'), ('scout', 'uav-001'),
                           ('supply', 'ugv-001'), ('정찰', 'uav-001'), ('보급', 'ugv-001'), ('máy bay', 'uav-001'),
                           ('drone', 'uav-001'), ('xe', 'ugv-001'), ('chó robot', 'qd-001'), ('robot 4 chân', 'qd-001'),
                           ('dog', 'qd-001'), ('로봇개', 'qd-001'), ('드론', 'uav-001'), ('uav-001', 'uav-001')):
            self.assertEqual(resolve_robot(text, CTX), ('ok', [want]), text)

    def test_ambiguous_clarifies(self):
        team = TEAM + [{'robot_id': 'ugv-002', 'vehicle_type': 'ugv', 'role': 'supply'}]
        r = Interpreter(Config()).interpret(dict(text='cho xe giữ vị trí', team=team))
        self.assertEqual(r['outcome'], 'clarify')
        self.assertIn('ugv-001', r['reply'])
        self.assertIn('ugv-002', r['reply'])

    def test_unknown_robot_refused(self):
        self.assertEqual(ask('uav-009 hold')['outcome'], 'refuse')


class Tools(unittest.TestCase):
    def test_scout_refused_for_ugv(self):
        for t in ('ugv-001 scout the area', 'cho xe trinh sát khu này', 'quadruped scout the area'):
            r = ask(t)
            self.assertEqual((r['outcome'], r['tasks']), ('refuse', []), t)

    def test_go_to_targets(self):
        self.assertEqual(ask('xe tiếp tế đi tới det-1')['tasks'][0]['args'], {'target': 'detection:det-1'})
        self.assertEqual(ask('uav-001 go to 10.2, 106.3')['tasks'][0]['args'], {'target': 'point:10.2,106.3'})
        self.assertEqual(ask('uav-001 go to the person')['tasks'][0]['args'], {'target': 'detection:det-1'})
        self.assertEqual(ask('uav-001 go to det-9')['tasks'], [])   # unknown id: refused as unknown robot, never guessed
        self.assertEqual(ask('uav-001 go to 95, 200')['outcome'], 'clarify')

    def test_yes_no_need_pending(self):
        self.assertEqual(ask('yes', pending=True)['outcome'], 'yes')
        self.assertEqual(ask('hủy', pending=True)['outcome'], 'no')
        self.assertEqual(ask('yes')['outcome'], 'refuse')

    def test_plan_validation(self):
        t = lambda i, a=(): dict(id=i, tool='hold', robot_id='uav-001', args={}, after=list(a))   # noqa: E731
        for plan in ([t('a'), t('a')], [t('a', ['z'])], [t('a', ['b']), t('b', ['a'])]):
            with self.assertRaises(Invalid):
                validate_plan(plan, CTX)


class Fallbacks(unittest.TestCase):
    def test_not_sure_clarifies_without_llm(self):
        self.assertEqual(ask('hôm nay trời đẹp quá')['outcome'], 'refuse')
        self.assertEqual(ask('hello how are you')['outcome'], 'refuse')
        self.assertEqual(ask('robot ơi làm gì đó đi')['outcome'], 'clarify')

    def test_llm_goes_through_validators(self):
        calls = []

        def llm(msgs, schema):
            calls.append(schema)
            return {'action': 'tool', 'name': 'scout_area', 'robot': 'ugv-001'}
        r = ask('hãy kiểm tra khu vực phía bắc giúp mình', llm=llm)
        self.assertEqual((r['outcome'], r['source']), ('refuse', 'llm'))         # UGV cannot scout, LLM or not
        self.assertEqual(len(calls), 1)
        ok = ask('kiểm tra phía bắc', llm=lambda m, s: {'action': 'tool', 'name': 'scout_area', 'robot': 'drone'})
        self.assertEqual((ok['outcome'], ok['tasks'][0]['robot_id']), ('call', 'uav-001'))
        bad = ask('kiểm tra phía bắc', llm=lambda m, s: {'action': 'tool', 'name': 'launch_missiles'})
        self.assertEqual(bad['outcome'], 'clarify')
        err = ask('kiểm tra phía bắc', llm=lambda m, s: 1 / 0)
        self.assertEqual(err['outcome'], 'clarify')

    def test_nlu_signal(self):
        class N:
            def interpret(self, text, lang):
                return {}, ('call', {'tool': 'status'})
        self.assertEqual(ask('hôm nay trời đẹp quá', nlu=N())['source'], 'nlu')


class SmokeFixes(unittest.TestCase):
    team = [{'robot_id': 'uav-001', 'vehicle_type': 'uav', 'role': 'scout'},
            {'robot_id': 'ugv-001', 'vehicle_type': 'ugv', 'role': 'supply'},
            {'robot_id': 'quadruped-001', 'vehicle_type': 'quadruped', 'role': 'approach'}]
    one = [{'id': 'victim-1', 'lat': 10.0, 'lon': 106.0, 'label': 'victim'}]

    def ask(self, text, dets):
        return Interpreter(Config()).interpret(dict(text=text, team=self.team, detections=dets, area=AREA))

    def test_go_to_victim(self):
        for t, rid in (('send the ugv to the victim', 'ugv-001'), ('cho xe tới chỗ nạn nhân', 'ugv-001'),
                       ('로봇개를 구조 대상에게 보내', 'quadruped-001'), ('send the ugv to the person', 'ugv-001')):
            r = self.ask(t, self.one)
            self.assertEqual([(x['tool'], x['robot_id'], x['args']) for x in r['tasks']],
                             [('go_to', rid, {'target': 'detection:victim-1'})], t)

    def test_team_to_victim_is_ground_only(self):
        r = self.ask('cho cả đội tới nạn nhân', self.one)
        self.assertEqual(sorted(x['robot_id'] for x in r['tasks']), ['quadruped-001', 'ugv-001'])

    def test_victim_several_or_none(self):
        two = self.one + [{'id': 'victim-2', 'lat': 10.1, 'lon': 106.1, 'label': 'victim'}]
        r = self.ask('send the ugv to the victim', two)
        self.assertEqual(r['outcome'], 'clarify')
        self.assertIn('victim-1', r['reply'])
        self.assertIn('victim-2', r['reply'])
        r = self.ask('send the ugv to the victim', [])
        self.assertEqual(r['outcome'], 'clarify')
        self.assertIn('No detection', r['reply'])

    def test_human_replies(self):
        self.assertEqual(self.ask('uav-001 trinh sát khu này', [])['reply'],
                         'Đề xuất: uav-001 quét khu vực. Bấm Gửi để xác nhận.')
        self.assertIn('quadruped-001 đi tới victim-1', self.ask('chó robot tới nạn nhân', self.one)['reply'])
        self.assertIn('ugv-001 về điểm xuất phát', self.ask('ugv-001 về nhà', [])['reply'])
        self.assertIn('returns to launch', self.ask('ugv-001 return home', [])['reply'])
        self.assertIn('출발점으로 복귀', self.ask('ugv-001 복귀', [])['reply'])
        self.assertNotIn('scout_area', self.ask('uav-001 scout the area', [])['reply'])
        self.assertIn('chỉ xem thông tin', self.ask('trạng thái drone', [])['reply'])
        self.assertIn('read-only', self.ask('status', [])['reply'])


class Http(unittest.TestCase):
    def test_round_trip(self):
        import os
        import tempfile
        log = tempfile.mktemp(suffix='.jsonl')
        cfg = Config(addr='127.0.0.1:0', log=log)
        srv = serve(cfg)
        threading.Thread(target=srv.serve_forever, daemon=True).start()
        base = 'http://127.0.0.1:%d' % srv.server_address[1]
        try:
            self.assertTrue(json.load(urllib.request.urlopen(base + '/healthz'))['ok'])
            body = json.dumps(dict(text='giải cứu khu này', lang='auto', team=TEAM, detections=DET, area=AREA,
                                   pending=False)).encode()
            r = json.load(urllib.request.urlopen(urllib.request.Request(
                base + '/v1/interpret', body, {'Content-Type': 'application/json'})))
            self.assertEqual(set(r), {'outcome', 'reply', 'lang', 'source', 'skill', 'tasks'})
            self.assertEqual((r['outcome'], r['lang'], r['source'], r['skill']), ('call', 'vi', 'parser', 'rescue'))
            self.assertEqual(set(r['tasks'][0]), {'id', 'tool', 'robot_id', 'args', 'after'})
            with self.assertRaises(urllib.error.HTTPError) as e:
                urllib.request.urlopen(urllib.request.Request(base + '/v1/interpret', b'{}'))
            self.assertEqual(e.exception.code, 400)
            lines = open(log, encoding='utf-8').read().splitlines()
            self.assertEqual(json.loads(lines[0])['request']['text'], 'giải cứu khu này')
        finally:
            srv.shutdown()
            if os.path.exists(log):
                os.remove(log)


if __name__ == '__main__':
    unittest.main()
