"""Actual Go authority writer -> C++ receiver/core; offline, no robot connection."""
import os
from pathlib import Path
import subprocess
import tempfile

ROOT = Path(__file__).resolve().parent
REPO = ROOT.parent.parent
SHA = Path(os.environ.get("MAVLINK_SHA_DIR", "/home/ansl/miniconda3/envs/multi_agent_ugv/lib/python3.10/site-packages/pymavlink/generator/C/include_v2.0"))
GO = os.environ.get("GO", "/tmp/go/bin/go")
with tempfile.TemporaryDirectory(prefix="ansl-authority-peer-") as directory:
    target = Path(directory)
    fixture = target / "authority.bin"
    env = dict(os.environ, ANSL_AUTHORITY_PEER_FILE=str(fixture))
    subprocess.run([GO, "test", "./internal/edge/adapters/mavlink", "-run", "^TestManualAuthorityPeerFixture$", "-count=1"], cwd=REPO / "backend", env=env, check=True)
    subprocess.run(["g++", "-std=c++14", "-Wall", "-Wextra", "-Werror", "-pedantic", "-fsanitize=address,undefined", "-fno-omit-frame-pointer", "-I", str(ROOT), "-I", str(SHA), str(ROOT / "test_authority_peer.cpp"), "-o", str(target / "peer-test")], check=True)
    subprocess.run([str(target / "peer-test"), str(fixture)], check=True)
print("Go -> C++ authenticated authority/motion peer PASS (offline, not target firmware)")
