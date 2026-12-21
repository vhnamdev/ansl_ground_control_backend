#!/usr/bin/env python3
"""Offline installer checks. No root, services, network or real binary needed."""
import hashlib
import os
from pathlib import Path
import pwd
import shlex
import shutil
import subprocess
import tempfile
import unittest


class InstallerTest(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory(prefix='robot-kit-test-')
        self.addCleanup(self.temp.cleanup)
        directory = Path(self.temp.name)
        self.binary = directory / 'dummy edge'
        self.binary.write_bytes(b'robot-kit dummy binary\n')
        self.digest = hashlib.sha256(self.binary.read_bytes()).hexdigest()
        self.script = Path(__file__).resolve().with_name('install.sh')
        self.env = os.environ.copy()
        guards = directory / 'guards'
        guards.mkdir()
        # A dry run must not even invoke a mutating command.
        for name in ('install', 'systemctl', 'usermod', 'chmod', 'chown', 'cp', 'mv'):
            path = guards / name
            path.write_text('#!/bin/sh\necho "unexpected mutation" >&2\nexit 99\n')
            path.chmod(0o755)
        self.env['PATH'] = str(guards) + os.pathsep + self.env['PATH']
        self.base = ['bash', str(self.script), '--robot-user', pwd.getpwuid(os.getuid()).pw_name,
                     '--edge-binary', str(self.binary), '--ros-domain-id', '43']

    def run_installer(self, *flags):
        return subprocess.run(self.base + list(flags), env=self.env, text=True,
                              capture_output=True, check=False)

    def run_functions(self, names, command, *args, **environment):
        # Exercise the installer's real rendering, preflight and file-writing seams
        # in a temporary directory, without the system installation entry point.
        script = self.script.read_text()
        functions = []
        for name in names:
            start = script.index(name + '() {\n')
            end = script.index('\n}\n', start) + 3
            functions.append(script[start:end])
        return subprocess.run(['bash', '-euc', '\n'.join(functions) + '\n' + command,
                               'test', *map(str, args)],
                              env={**self.env, **environment}, text=True,
                              capture_output=True, check=False)

    def test_default_and_explicit_dry_run(self):
        for flags in ((), ('--dry-run', '--edge-sha256', self.digest.upper())):
            with self.subTest(flags=flags):
                result = self.run_installer(*flags)
                self.assertEqual(result.returncode, 0, result.stderr)
                self.assertIn('Mode: dry-run', result.stdout)
                self.assertIn(self.digest, result.stdout)
                self.assertIn('+ systemctl daemon-reload', result.stdout)
                self.assertIn('+ systemctl enable', result.stdout)
                self.assertIn('state.conf', result.stdout)
                self.assertIn('MID360_config.json', result.stdout)
                repo = self.script.parents[3]
                home = pwd.getpwuid(os.getuid()).pw_dir
                for node in ('orgcs_local_map.py', 'local_map_core.py'):
                    self.assertIn(str(repo / 'edge/ros/orgcs_local_map' / node), result.stdout)
                self.assertIn(str(repo / 'edge/ros/orgcs_local_map/run_fastlio.sh'), result.stdout)
                for name in ('run_fastlio.sh', 'run.sh', 'mid360_pc2.yaml'):
                    self.assertIn(f'{home}/slam_ws/orgcs/{name}', result.stdout)
                user = pwd.getpwuid(os.getuid()).pw_name
                self.assertIn(f'({user}:', result.stdout)
                self.assertNotIn('/opt/orgcs/run_fastlio.sh', result.stdout)
                self.assertNotIn('systemctl start ', result.stdout)
                self.assertNotIn('systemctl restart ', result.stdout)
                self.assertNotIn('pf_ca_ws', result.stdout)
                self.assertNotIn('unexpected mutation', result.stderr)
        self.assertEqual(self.binary.read_bytes(), b'robot-kit dummy binary\n')

    def test_ros_domain_is_required(self):
        self.base = self.base[:-2]
        result = self.run_installer()
        self.assertNotEqual(result.returncode, 0)
        self.assertIn('--ros-domain-id is required', result.stderr)
        self.assertNotIn('+ install', result.stdout)

    def test_optional_navigation_installed_without_enable(self):
        result = self.run_installer('--with-nav')
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertIn('/opt/orgcs/nav/core/navigation.py', result.stdout)
        self.assertIn('/etc/systemd/system/orgcs-nav.service', result.stdout)
        enable = next(line for line in result.stdout.splitlines() if line.startswith('+ systemctl enable'))
        self.assertNotIn('orgcs-nav', enable)
        self.assertNotIn('systemctl start', result.stdout)
        self.assertIn('remains disabled', result.stdout)
        unit = self.script.parents[3] / 'edge/ros/orgcs_nav/orgcs-nav.service'
        rendered = self.run_functions(['render'], 'render "$1"', unit,
                                      ROBOT_USER='robot', ROBOT_HOME='/home/robot', ROS_DOMAIN_ID='43')
        self.assertEqual(rendered.returncode, 0, rendered.stderr)
        self.assertIn('User=robot', rendered.stdout)
        self.assertIn('EnvironmentFile=/etc/orgcs/ros.env', rendered.stdout)
        self.assertIn('--dry-run', rendered.stdout)
        self.assertIn('Restart=on-failure', rendered.stdout)

    def test_live_launch_artifacts(self):
        kit = self.script.parent
        self.assertFalse((kit / 'local_map').exists())
        self.assertFalse((kit / 'run_fastlio.sh').exists())
        refs = kit.parent / 'reference'
        if not (refs / 'ugv-202/slam-run.sh').exists():
            self.skipTest('private reference snapshots are not present')
        template = (kit / 'slam/run.sh.template').read_bytes()
        for robot, domain in (('ugv-201', b'42'), ('ugv-202', b'43')):
            self.assertEqual(template.replace(b'@ROS_DOMAIN_ID@', domain),
                             (refs / robot / 'slam-run.sh').read_bytes())
        self.assertEqual((kit / 'slam/mid360_pc2.yaml').read_bytes(),
                         (refs / 'ugv-202/mid360_pc2.yaml').read_bytes())
        capture = (refs / 'ugv-202/slam-orgcs-dir.txt').read_bytes()
        watchdog = capture.split(b'/slam_ws/orgcs/run_fastlio.sh\n', 1)[1].split(b'##### ', 1)[0]
        self.assertEqual((self.script.parents[3] / 'edge/ros/orgcs_local_map/run_fastlio.sh').read_bytes(),
                         watchdog)

    def test_wrappers_mirror_captured_commands(self):
        kit = self.script.parent
        refs = kit.parent / 'reference'
        if not (refs / 'ugv-202/nuc-config.txt').exists():
            self.skipTest('private reference snapshots are not present')
        mapper = (kit / 'run_local_map.sh').read_text().splitlines()[-1]
        for robot in ('ugv-201', 'ugv-202'):
            captured = (refs / robot / 'nuc-config.txt').read_text()
            self.assertIn(f"ExecStart=/bin/bash -lc '{mapper}'", captured)
            live = next(line for line in captured.splitlines()
                        if line.startswith('ExecStart=') and 'ros2 run livox_' in line)
            expected = live.split('exec ros2 ', 1)[1].rstrip("'")
            actual = (kit / 'run_livox.sh').read_text().split('exec ros2 ', 1)[1]
            actual = actual.replace('\\\n', '').replace(
                '${LIVOX_CONFIG:?Set LIVOX_CONFIG in ros.env}',
                '/home/ansl/ws_livox/install/livox_ros_driver2/share/livox_ros_driver2/config/MID360_config.json')
            self.assertEqual(shlex.split(actual), shlex.split(expected))
        bridge = self.script.parents[3] / 'deploy/edge/orgcs-lidar-bridge.py'
        self.assertEqual((kit / bridge.name).read_bytes(), bridge.read_bytes())

    def test_standalone_kit_is_refused(self):
        checkout = Path(self.temp.name) / 'checkout'
        kit = checkout / 'deploy/robot-kit/nuc'
        kit.mkdir(parents=True)
        shutil.copyfile(self.script, kit / 'install.sh')
        self.base[1] = str(kit / 'install.sh')
        result = self.run_installer()
        self.assertNotEqual(result.returncode, 0)
        self.assertIn('missing source:', result.stderr)
        self.assertNotIn('+ install', result.stdout)

    def test_domain_rendering_and_service_paths(self):
        kit = self.script.parent
        for domain in ('0', '42', '43', '232'):
            with self.subTest(domain=domain):
                rendered = {}
                for path in [kit / 'ros.env.template', kit / 'slam/run.sh.template',
                             *sorted((kit / 'systemd').glob('*.service'))]:
                    result = self.run_functions(['render'], 'render "$1"', path,
                                                ROBOT_USER='robot', ROBOT_HOME='/home/robot',
                                                ROS_DOMAIN_ID=domain)
                    self.assertEqual(result.returncode, 0, result.stderr)
                    self.assertNotIn('@ROS_DOMAIN_ID@', result.stdout)
                    self.assertNotIn('@ROBOT_', result.stdout)
                    rendered[path.name] = result.stdout
                self.assertIn(f"ROS_DOMAIN_ID='{domain}'", rendered['ros.env.template'])
                self.assertIn(f'export ROS_DOMAIN_ID={domain}\n', rendered['run.sh.template'])
                self.assertIn('ExecStart=/home/robot/slam_ws/orgcs/run_fastlio.sh',
                              rendered['orgcs-fastlio.service'])
                for unit in ('livox-driver', 'orgcs-fastlio', 'orgcs-local-map', 'orgcs-lidar-bridge'):
                    self.assertIn('EnvironmentFile=/etc/orgcs/ros.env', rendered[unit + '.service'])
                for unit in ('livox-driver', 'orgcs-local-map', 'orgcs-lidar-bridge'):
                    self.assertIn("ExecStart=/bin/bash -lc 'exec /opt/orgcs/run_", rendered[unit + '.service'])

    def test_existing_domain_must_match(self):
        path = Path(self.temp.name) / 'ros.env'
        for content, success in (("ROS_DOMAIN_ID='43'\n", True),
                                 ('ROS_DOMAIN_ID=43 # robot\n', False),
                                 ("ROS_DOMAIN_ID='42'\n", False),
                                 ('# no domain\n', False),
                                 ('ROS_DOMAIN_ID=43\nROS_DOMAIN_ID=42\n', False),
                                 ("ROS_DOMAIN_ID='43\n", False)):
            with self.subTest(content=content):
                path.write_text(content)
                result = self.run_functions(['check_ros_domain'], 'check_ros_domain "$1"',
                                            path, ROS_DOMAIN_ID='43')
                self.assertEqual(result.returncode == 0, success, result.stderr)
                self.assertEqual(path.read_text(), content)

    def test_file_install_preserves_exact_bytes_and_robot_owner(self):
        kit = self.script.parent
        repo = self.script.parents[3]
        user = pwd.getpwuid(os.getuid()).pw_name
        destination = Path(self.temp.name) / 'installed'
        for source, render in ((repo / 'edge/ros/orgcs_local_map/run_fastlio.sh', 'false'),
                               (kit / 'slam/run.sh.template', 'true'),
                               (kit / 'slam/mid360_pc2.yaml', 'false'),
                               (repo / 'edge/ros/orgcs_local_map/orgcs_local_map.py', 'false'),
                               (repo / 'edge/ros/orgcs_local_map/local_map_core.py', 'false')):
            with self.subTest(source=source):
                # Only ownership needs privilege. Record that request; all other
                # file operations run for real, entirely inside this tempdir.
                result = self.run_functions(['render', 'put'],
                    'chown() { printf "owner=%s\\n" "$1"; }\n'
                    'put "$1" "$2" 0755 "$ROBOT_USER" "$3" "$ROBOT_USER"',
                    source, destination, render, MODE='apply', STAMP='test',
                    STAGED='', ROBOT_USER=user, ROBOT_HOME='/home/robot', ROS_DOMAIN_ID='43',
                    PATH=os.environ['PATH'])
                self.assertEqual(result.returncode, 0, result.stderr)
                expected = source.read_bytes().replace(b'@ROS_DOMAIN_ID@', b'43') if render == 'true' else source.read_bytes()
                self.assertEqual(destination.read_bytes(), expected)
                self.assertIn(f'owner={user}:{user}', result.stdout)

    def test_bad_inputs_fail_before_actions(self):
        for flags in (('--edge-sha256', '0' * 64), ('--edge-sha256', 'short'),
                      ('--ros-domain-id', '233'), ('--ros-domain-id', '-1'),
                      ('--robot-user', 'invalid user'), ('--edge-binary',)):
            with self.subTest(flags=flags):
                result = self.run_installer(*flags)
                self.assertNotEqual(result.returncode, 0)
                self.assertNotIn('+ install', result.stdout)

    @unittest.skipIf(os.geteuid() == 0, 'non-root guard needs an ordinary user')
    def test_non_root_apply_is_refused(self):
        result = self.run_installer('--apply', '--edge-sha256', self.digest)
        self.assertNotEqual(result.returncode, 0)
        self.assertIn('--apply requires root', result.stderr)
        self.assertNotIn('+ install', result.stdout)


if __name__ == '__main__':
    unittest.main()
