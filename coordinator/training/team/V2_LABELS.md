# Team NLU v2: proposed labels (not trained yet)

The v1 model (`labels.py`) knows 5 task acts and 3 skill acts and has no goal or constraint labels. Spec section 8/9:
the NLU outputs a **goal or a direct tool, constraints, and slots**; the planner (`orgcs_coordinator/planner/`) does the
rest. Everything below is derived from the tool registry (`harness/tools/`) and the goals in spec section 9.

## kinds (head 1, single label)

| kind | meaning | v1 |
|---|---|---|
| `task` | one or more direct tools (`scout_area go_to hold return_home`) | yes |
| `goal` | a goal for the planner (replaces `skill`) | renamed from `skill` |
| `question` | READ tool: status, nearest, eta, list_detections | replaces `status` |
| `stop`, `cancel`, `refuse`, `clarify`, `yes`, `no` | unchanged | yes |

## acts (head 2, multi-label, thresholded)

- direct tools: `scout_area go_to hold return_home`
- goals: `rescue search respond regroup recall hold_all`
- questions: `status nearest eta list_detections`

(`get_team`, `get_robot` and `get_area` are reached through `status`; `survey_area` is never named by the user, the planner
picks it when no UAV is available.)

## span tags (head 3, BIO)

Existing: `ROBOT ROLE TYPE TEAM TARGET LAT LON AREA`. New, for constraints:

- `PREFER_REF`, `EXCLUDE_REF`, `ONLY_REF`: the robot, role or type words after a constraint marker
  (`ưu tiên ugv-001`, `trừ uav`, `only quadruped`, `ugv-001 우선`). Marker words stay `O`; the planner reads the
  reference text with `resolve_robot`. Until retrained, `planner/constraints.py` extracts them by rule before the NLU runs.

## data

1. `generate.registry_phrases()` returns each tool's `phrases` (vi/en/ko) in the generator's slot syntax; add one
   template table per goal with the same shape (a `phrases` dict on a goal module is the natural next step).
2. Constraint sentences: take any goal/task template and append a constraint clause (3 markers x 3 languages x
   id/role/type), tag the reference span `PREFER_REF` / `EXCLUDE_REF` / `ONLY_REF`.
3. Questions: `nearest` and `eta` need `TARGET` (and `ROBOT` for `eta`); label as `kind=question`.
4. Keep the sealed set discipline: re-seal after adding the new acts, then compare with REPORT_v1.
