import unittest

from orgcs_health import bridge_line, ca_link

LOG = ('[serial_ca_bridge]: TX seq=236 status=FORWARD speed=0.300m/s serial=OPEN tx=3308 err=4 pf_rx=1947 pf_reject=0\n'
       '[serial_ca_bridge]: TX seq=000 status=FORWARD speed=0.300m/s serial=OPEN tx=3328 err=4 pf_rx=1960 pf_reject=0\n')


class T(unittest.TestCase):
    def test_bridge_line_takes_last(self):
        self.assertEqual(bridge_line(LOG), ('OPEN', 3328, 1960))
        self.assertIsNone(bridge_line('Cannot open serial port'))

    def test_ca_link(self):
        self.assertFalse(ca_link(None, ('OPEN', 1, 5), False)[0])            # FTDI gone (12-07 13:27)
        self.assertFalse(ca_link(None, ('CLOSED', 44, 41), True)[0])
        self.assertFalse(ca_link(('OPEN', 1, 1947), ('OPEN', 9, 1947), True)[0])   # TX/RX wires: no frames back
        self.assertTrue(ca_link(('OPEN', 1, 1947), ('OPEN', 9, 1960), True)[0])


if __name__ == '__main__':
    unittest.main()
