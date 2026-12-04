# Ported from multi_agent_ugv/ugv_ws/src/ugv_coordinator/test/test_quantities.py, copied 2026-11-30; imports retargeted to orgcs_coordinator.ugv_nlu.
import unittest
from orgcs_coordinator.ugv_nlu.quantities import grounded_call,mentions


class QuantitiesTest(unittest.TestCase):
    def test_spoken_numbers_signs_and_decimal(self):
        self.assertEqual(mentions('point minus two comma seven'),[-2.,7.])
        self.assertEqual(mentions('drive at zero point five meters per second'),[.5])
        self.assertEqual(mentions('objects twenty three and eight'),[23.,8.])
        self.assertEqual(mentions('go to -2.5, 7'),[-2.5,7.])

    def test_no_invented_y_or_silently_changed_speed(self):
        for call,text in [(dict(tool='go_to',x=5,y=0),'go to x five'),
                          (dict(tool='go_to',x=5,y=5),'go to x five'),
                          (dict(tool='drive',direction='forward'),'drive at two meters per second'),
                          (dict(tool='drive',direction='forward',speed_mps=.2),'drive at two meters per second')]:
            with self.assertRaises(ValueError):grounded_call(call,text)

    def test_numbers_in_command_are_not_lost_or_changed(self):
        call=dict(tool='distance',a='three',b='eight')
        self.assertEqual(grounded_call(call,'detections three and eight'),dict(tool='distance',a=3.,b=8.))
        self.assertEqual(call['a'],'three')

    def test_no_extra_numbers_needed_for_plain_forward(self):
        call=dict(tool='drive',direction='forward')
        self.assertEqual(grounded_call(call,'Please advance'),call)

    def test_local_task_references_are_not_quantities(self):
        call=dict(tool='plan',tasks=[dict(id='a',tool='find',label='car'),
                                    dict(id='b',tool='go_to_object',object='a')])
        self.assertEqual(grounded_call(call,'find the car then go to it'),call)


if __name__=='__main__':unittest.main()
