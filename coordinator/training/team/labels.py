"""Label design of the team NLU (same architecture as the UGV unified NLU, drive head dropped)."""
KINDS = ('task', 'skill', 'status', 'stop', 'cancel', 'refuse', 'clarify', 'yes', 'no')
# v3 (2026-12-06): mission tools and team skills added; must match orgcs_coordinator/team/nlu_assemble.py
TASK_ACTS = ('scout_area', 'go_to', 'hold', 'return_home', 'list_detections',
             'takeoff', 'land', 'pause_mission', 'resume_mission', 'orbit', 'spiral_search', 'patrol', 'deliver')
SKILL_ACTS = ('rescue', 'regroup', 'recall', 'triage', 'perimeter')
ACTS = TASK_ACTS + SKILL_ACTS
SPAN_TAGS = ('ROBOT', 'ROLE', 'TYPE', 'TEAM', 'TARGET', 'LAT', 'LON', 'AREA')
TAGS = ('O',) + tuple(f'{p}-{t}' for t in SPAN_TAGS for p in 'BI')
MAX_LEN = 128
