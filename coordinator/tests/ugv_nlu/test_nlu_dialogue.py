# Ported from multi_agent_ugv/ugv_ws/src/ugv_coordinator/test/test_nlu_dialogue.py, copied 2026-11-30; imports retargeted to orgcs_coordinator.ugv_nlu.
"""NLU interpreter inside the v5 ControlDialogue (plan 2026-11-20 Task 5): no LLM, template replies."""
import unittest

from orgcs_coordinator.ugv_nlu.dialogue import ControlDialogue
from orgcs_coordinator.ugv_nlu.nlu_dialogue import NluInterpreter, reply_text


class Fake:
    """interpret(text, lang, active) -> (prediction, (outcome, value)) from a table."""
    def __init__(self, table):
        self.table = table

    def interpret(self, text, lang='en', active=()):
        kind_p, out = self.table[text]
        return dict(text=text, kind_p=kind_p, dir_p=kind_p), out


DRIVE = {'tool': 'drive', 'direction': 'left'}
TABLE = {'stop': (.6, ('call', {'tool': 'stop'})), 'left sure': (.995, ('call', DRIVE)),
         'left maybe': (.93, ('call', DRIVE)), 'yes': (.99, ('yes', None)), 'no': (.99, ('no', None)),
         'weather?': (.99, ('refuse', None)), 'go there': (.99, ('clarify', 'kind'))}


def dialogue(**kw):
    return ControlDialogue(NluInterpreter(Fake(TABLE), **kw), confirm_commands=False)


class Flow(unittest.TestCase):
    def test_stop_executes_immediately(self):
        r = dialogue().respond('stop', {}, 'en')
        self.assertEqual(r['call'], {'tool': 'stop'})

    def test_confident_drive_executes_unsure_drive_asks(self):
        self.assertEqual(dialogue().respond('left sure', {}, 'en')['call'], DRIVE)
        d = dialogue()
        r = d.respond('left maybe', {}, 'vi')
        self.assertIsNone(r['call'])
        self.assertIn('rẽ trái', r['reply'])
        self.assertEqual(d.respond('yes', {}, 'vi')['call'], DRIVE)          # confirmation executes the pending call

    def test_always_confirm_mode(self):
        d = dialogue(confirm_threshold=1.01)
        self.assertIsNone(d.respond('left sure', {}, 'en')['call'])
        self.assertIsNone(d.respond('no', {}, 'en')['call'])
        self.assertIsNone(d.respond('yes', {}, 'en')['call'])              # nothing pending any more

    def test_yes_without_pending_executes_nothing(self):
        r = dialogue().respond('yes', {}, 'en')
        self.assertIsNone(r['call'])

    def test_refuse_and_clarify_templates_in_the_user_language(self):
        self.assertEqual(dialogue().respond('weather?', {}, 'ko')['reply'], reply_text('refuse', 'ko'))
        r = dialogue().respond('go there', {}, 'vi')
        self.assertIsNone(r['call'])
        self.assertEqual(r['reply'], reply_text('clarify', 'vi'))
        self.assertNotEqual(reply_text('refuse', 'en'), reply_text('refuse', 'vi'))


if __name__ == '__main__':
    unittest.main()
