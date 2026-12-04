import unittest


def Rig(*a, **k):  # the full ROS Coordinator + LLM rig is not vendored; tests needing it are skipped
    raise unittest.SkipTest('needs the UGV Coordinator rig (not vendored)')
