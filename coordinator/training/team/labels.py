"""Label design of the team NLU (same architecture as the UGV unified NLU, drive head dropped)."""
KINDS = ('task', 'skill', 'status', 'stop', 'cancel', 'refuse', 'clarify', 'yes', 'no')
ACTS = ('scout_area', 'go_to', 'hold', 'return_home', 'list_detections', 'rescue', 'regroup', 'recall')
TASK_ACTS = ACTS[:5]
SKILL_ACTS = ACTS[5:]
SPAN_TAGS = ('ROBOT', 'ROLE', 'TYPE', 'TEAM', 'TARGET', 'LAT', 'LON', 'AREA')
TAGS = ('O',) + tuple(f'{p}-{t}' for t in SPAN_TAGS for p in 'BI')
MAX_LEN = 128
