import os, re, subprocess, tempfile, time, unittest

SCRIPT = os.path.join(os.path.dirname(os.path.abspath(__file__)), "run_fastlio.sh")


class RunFastlioWatchdog(unittest.TestCase):
    def setUp(self):
        self.d = tempfile.TemporaryDirectory()
        self.hb = os.path.join(self.d.name, "hb")
        run = os.path.join(self.d.name, "run.sh")
        with open(run, "w") as f:
            f.write(f"#!/bin/bash\necho $$ > {self.d.name}/pid\nexec sleep 120 >/dev/null\n")
        os.chmod(run, 0o755)
        self.env = dict(os.environ, HB=self.hb, RUN=run, GRACE="1", STALE="2")

    def kill_fake(self):  # async children ignore SIGINT, so the script cannot stop the fake itself
        try:
            os.kill(int(open(os.path.join(self.d.name, "pid")).read()), 9)
        except (OSError, ValueError):
            pass

    def tearDown(self):
        self.kill_fake()
        self.d.cleanup()

    def start(self):
        return subprocess.Popen(["bash", SCRIPT], env=self.env, stdout=subprocess.PIPE, text=True)

    def test_no_heartbeat_never_restarts(self):
        p = self.start()
        time.sleep(8)
        alive = p.poll() is None
        self.kill_fake()
        out = p.communicate(timeout=10)[0]
        self.assertTrue(alive, out)
        self.assertEqual(out.count("waiting for first healthy SLAM"), 1, out)
        self.assertNotIn("restarting", out)

    def test_stale_heartbeat_restarts_with_real_age(self):
        p = self.start()
        time.sleep(1)
        open(self.hb, "w").close()
        out = p.communicate(timeout=30)[0]
        self.assertEqual(p.returncode, 1, out)
        m = re.search(r"unhealthy for (\d+)s", out)
        self.assertTrue(m and int(m.group(1)) < 10, out)

    def test_first_heartbeat_deadline_restarts(self):
        self.env["FIRST_MAX"] = "4"
        p = self.start()
        out = p.communicate(timeout=30)[0]
        self.assertEqual(p.returncode, 1, out)
        self.assertRegex(out, r"no healthy SLAM for \d+s since start: restarting FAST-LIO")


if __name__ == "__main__":
    unittest.main()
