# orgcs-coordinator (phase 1: runtime)

Python service that turns operator text (VI / EN / KO) into a **proposed** team plan. It holds no token and calls no
control RPC; the frontend sends the plan under the operator's session. Spec:
`docs/superpowers/specs/2026-11-30-team-coordinator-nlu-design.md`.

Pipeline: stop rule -> team parser (alone only when the sentence is plainly one command) -> team NLU (optional, retrained) -> UGV NLU model (optional) -> LLM fallback (optional, off) -> clarify.
Every task goes through the same validators (robot in team, vehicle type allowed, target known, plan acyclic).

## Run

    cd coordinator
    PYTHONPATH=. python3 -m orgcs_coordinator          # 127.0.0.1:8095
    PYTHONPATH=. python3 -m pytest -q                  # (set PYTEST_DISABLE_PLUGIN_AUTOLOAD=1 if ROS pytest plugins break collection)

`POST /v1/interpret` and `GET /healthz`; request/response as in the spec's HTTP contract.

## API v2 (team agent harness; spec `docs/superpowers/specs/2026-11-30-team-agent-harness-design.md`, sections 8-9)

`POST /v2/session`, `/v2/interpret`, `/v2/event`, `/v2/transcribe`. Order in `/v2/interpret`: stop rule -> team NLU (if loaded
and confident) -> parser -> ask back. No LLM. Constraint words (`prefer`/`exclude`/`only`, vi/en/ko) are cut out of the text
first. Extras beyond the spec: `outcome` may be `answer` (READ questions), the response has `lang` and `superseded` (proposal
ids that are void now: replaced, cancelled or stopped).

- `orgcs_coordinator/harness/`: tool registry (`tools/*.py`, one tool per file with `phrases` for the NLU generator), schema validation,
  pre-hooks (in team, vehicle type, capabilities, online, battery for motion), READ/PROPOSE/STOP dispatch, trace, JSONL log.
  PROPOSE only returns a proposal; nothing in the coordinator executes a robot command.
- `orgcs_coordinator/planner/`: HTN goals (rescue, search, respond, regroup, recall, hold_all) -> methods -> harness calls; ETA
  allocation (Hungarian for several targets); event-driven replanning; sessions (in memory, TTL 2 h, max 50).
- `orgcs_coordinator/agent.py` ties them to the HTTP routes. `training/team/V2_LABELS.md` proposes the v2 NLU labels;
  `generate.registry_phrases()` reads the tools' phrases (no retraining yet).
- Config: `ORGCS_COORD_MIN_BATTERY` (default 30, pending the user's decision), `ORGCS_COORD_SPEEDS` (`uav=5,ugv=1.0,quadruped=0.6` m/s).

### Voice: `POST /v2/transcribe?lang=vi|en|ko|auto`

Body is the raw audio (browser MediaRecorder `audio/webm;codecs=opus`, or wav), max 5 MB / 30 s (413), bad lang or empty body (400),
`ORGCS_COORD_STT=off` (503). Returns `{text, lang, seconds, ms}` and nothing else: the client shows the transcript, then calls
`/v2/interpret` itself. faster-whisper (`large-v3-turbo` float16 on CUDA, else `small` int8 on CPU, loader vendored from
`multi_agent_ugv/.../voice.py`) loads lazily on the first request; `ORGCS_COORD_STT_MODEL` overrides the model name.
`faster_whisper` is only installed in the conda env, so run the service there:

    cd coordinator && PYTHONPATH=. ~/miniconda3/envs/multi_agent_ugv/bin/python -m orgcs_coordinator

Tests use system python (pytest) with a fake model; the real check is `ORGCS_COORD_STT_REAL=1` (needs that env with pytest).

## Environment

| Variable | Default | Meaning |
|---|---|---|
| `ORGCS_COORD_ADDR` | `127.0.0.1:8095` | listen address |
| `ORGCS_COORD_NLU_MODEL` | unset (NLU off) | OpenVINO model dir (model.xml, tokenizer.json, labels.json); needs `openvino`, `tokenizers`. Weights are not in the repo. |
| `ORGCS_COORD_TEAM_NLU_MODEL` | unset (off) | OpenVINO dir of the retrained team NLU (`training/team`, report in `training/team/REPORT_v1.md`); responses from it carry `source: "nlu"`. Weights are not in the repo. |
| `ORGCS_COORD_LLM_MODEL` | unset (LLM off) | ollama model name for the fallback |
| `ORGCS_COORD_OLLAMA_URL` | `http://127.0.0.1:11434` | ollama host |
| `ORGCS_COORD_LOG` | unset (no log) | JSONL file, one `{ts, request, response}` per call (future training data) |

## Layout

- `orgcs_coordinator/ugv_nlu/` vendored from `multi_agent_ugv/ugv_ws` (each file has its source header). No ROS.
- `orgcs_coordinator/team/` new: tools + validators, robot resolution, skills, plan validation, rule parser, replies.
- `tests/ugv_nlu/` ported UGV tests (those needing the ROS `Coordinator` rig are skipped).
- `training/nlu`, `training/command_model`: UGV training sources, copied unchanged. `training/team`: team NLU (labels, generator, net/train/export, sealed set, sealed evaluation, REPORT_v1).

## Limits

The UGV NLU model (`ORGCS_COORD_NLU_MODEL`) only knows single-vehicle commands. The team NLU (`ORGCS_COORD_TEAM_NLU_MODEL`)
is trained on generated sentences only; see REPORT_v1 for what is and is not measured.
