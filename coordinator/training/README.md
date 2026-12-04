# Training sources copied 2026-11-30 from multi_agent_ugv/ugv_ws/eval/{nlu,command_model}, UNCHANGED.

Not yet adapted: imports still reference the original `eval.*` / `ugv_coordinator` packages, data paths are UGV-specific, and there are no team (tool/skill/ROBOT/ROLE/AREA/TARGET) phrases yet. Retraining for team intents is a later task.

`team/` (2026-11-30) is the adapted version: team labels, generator, train/export/threshold scripts, sealed set (never train on it), REPORT_v1.md. Run from `coordinator/` with `PYTHONPATH=.` and the conda env `multi_agent_ugv` (torch, transformers, openvino).
