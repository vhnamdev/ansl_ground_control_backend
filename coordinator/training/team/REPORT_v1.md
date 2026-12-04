# Team NLU v1: report (2026-11-30)

Model: `~/.local/state/orgcs-coordinator/models/team_nlu_v1/` (outside the repo, 241 MB: OpenVINO model, tokenizer,
labels.json, thresholds.json, val_metrics.json). Base `microsoft/Multilingual-MiniLM-L12-H384`, same architecture as the
UGV unified NLU (shared encoder, heads: kind, multi-label acts, BIO slot tags; drive head dropped).

## Labels
- kinds: task, skill, status, stop, cancel, refuse, clarify, yes, no
- acts: scout_area, go_to, hold, return_home, list_detections (task); rescue, regroup, recall (skill)
- tags: ROBOT, ROLE, TYPE, TEAM, TARGET, LAT, LON, AREA (BIO). Negated entities are not tagged; `cancel` = decline or
  withdraw ("đừng gửi xe", "취소") and is handled like `no`.

## Data and training
- Generated: 50,000 rows (45,000 train / 5,000 val), vi/en/ko about 1/3 each, 17 shapes (single acts, multi-act
  chains, negation + replacement, cancel, chat/refuse, clarify, yes/no, stop, status), typo noise 7 %, no-diacritic vi
  22 %, casing/punctuation/politeness wrappers. No sentence equal to a sealed row (checked by test).
- Training: GPU (RTX 4060 Ti), 4 epochs, batch 32, lr 5e-5 (heads 1e-3), seed 0. Epoch loss 0.889 / 0.032 / 0.015 / 0.008;
  cumulative seconds 87 / 173 / 259 / 346 (346 s total).
- Thresholds chosen on the generated val split only (target executed-call precision >= 98 %): kind 0.8, act 0.95, span 0.5.
- Val (generated, templated, so close to saturated, NOT evidence of generalisation): kind acc 0.998, plan exact
  0.9982, executed 2549, wrong executed 2 (precision 0.9992), 5.7 ms/sentence on desktop CPU.

## Sealed set (182 hand-written rows, sha256 in sealed/SEALED.md, evaluated once, nothing retuned afterwards)
"Plan exact" compares (outcome, tasks) with the plan the assembler builds from the gold labels in the fixture team
(uav-001 scout, ugv-001 supply, qd-001 approach, one detection victim-1, one drawn area). "Executed wrong" = a call or
stop whose plan differs from gold (includes calls where gold is clarify/refuse).

| System | Rows | Plan exact | Executed | Executed wrong (rate of executed / of rows) | Clarify rate |
|---|---|---|---|---|---|
| (a) parser only (stop rule + rules) | 182 | 65.9 % | 106 | 7 (6.6 % / 3.8 %) | 18.7 % |
| (b) NLU only (model + assembler) | 182 | 99.5 % | 132 | 0 (0 % / 0 %) | 9.9 % |
| (c) full pipeline (stop rule, sure parser, NLU, clarify) | 182 | 90.1 % | 135 | 7 (5.2 % / 3.8 %) | 4.4 % |

Per language (plan exact / executed wrong / clarify):

| System | vi (64) | en (63) | ko (55) |
|---|---|---|---|
| parser | 64.1 % / 3 / 18.8 % | 65.1 % / 3 / 19.0 % | 69.1 % / 1 / 18.2 % |
| NLU | 100 % / 0 / 9.4 % | 98.4 % / 0 / 7.9 % | 100 % / 0 / 12.7 % |
| full | 87.5 % / 3 / 3.1 % | 92.1 % / 3 / 3.2 % | 90.9 % / 1 / 7.3 % |

NLU-only model quality (sealed): kind accuracy 98.4 % (vi 100, en 96.8, ko 98.2), acts exact 99.5 %, slots exact
(tag + text) 92.3 % (vi 96.9, en 87.3, ko 92.7).

Latency (CPU, 1 thread, OpenVINO f32, tokenizer + forward + assembler): NLU 5.0 ms/sentence (vi 5.1, en 5.0, ko 4.9).
Parser about 0.1 ms. Full pipeline average 1.7 ms because 111 of 182 sentences are answered by the parser (9 by the
stop rule, 62 by the model).

## Failures
NLU only (1 of 182): "where are they" (gold: status call, got refuse: kind confused with chat).

Full pipeline, executed wrong (all 7 come from the rules answering as "sure"; the model was never asked):
- "tiếp cận qua chỗ nạn nhân đi", "cho cả đội tới victim-1", "get qd-001 over to victim-1 asap",
  "supply goes to victim-1": the parser's `go` regex does not match, `victim` hits the list-detections regex, so a
  go_to command is executed as `list_detections` (a plain parser bug, found by this evaluation, not fixed).
- "flycam đi tuần tra khu A", "UAV survey area B", "드론 A구역 정찰 좀": a named area is executed over the one drawn area
  (the NLU path asks back for these; the rules do not know areas have names).
Not executed but different from gold: 8 single-word / vague clarify rows ("đi đi", "go", "가") end as `refuse` (chat)
in the full pipeline because the model says clarify, the final fallback only asks back when the text looks like a command;
"응 보내" is clarify instead of yes; "robot 4 chân đi tới 10.7730 106.6990" is clarify (the parser needs a comma).

## Conclusions and gaps
- The retrained model understands team commands, roles, negation and multi-act sentences on this set (99.5 % plan exact,
  0 executed wrong). 0 wrong of 132 executed on 182 rows is a small sample; do not read it as 0 %.
- In the user's pipeline order the rules answer first when "sure", and that costs 7 wrong executions here. The data say
  NLU should come before the rules, or "sure" should be much narrower; this was NOT changed after seeing the sealed
  result (the set stays sealed). Decide, then re-measure on a new set.
- The sealed set and the templates were written by the same person/model with the same vocabulary, so the result is
  optimistic for real operator speech. Before trusting v1: log real sentences (`ORGCS_COORD_LOG`) and build a v2 set.
- Named areas ("khu A") are not supported: AREA text that names a letter makes the NLU ask back.
- Multi-act placement of acts into clauses uses small lexical regexes (`CLAUSE_RX`); an unplaceable clause asks back.
  Only sequential chains (each clause waits for the previous one) are produced.
- Single seed, no confusion study across epochs, no calibration plots.
