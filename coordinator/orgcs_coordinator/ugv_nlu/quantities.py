# Vendored from multi_agent_ugv/ugv_ws/src/ugv_coordinator/ugv_coordinator/quantities.py, copied 2026-11-30.
# Modifications: none to logic; only the package name in the (relative) imports is unchanged. No ROS dependency.
"""Conservative grounding of numeric proposals in the original transcript, independent of LLM generation.

Digits and bounded English, Vietnamese and Korean spoken numbers share one parser. Unsupported numbers clarify,
never acquire invented coordinates. This is a validation parser, not an intent classifier.
"""
from collections import Counter
import copy

from .numbers import mentions, parse_number

NUMERIC={'x','y','object','a','b','speed_mps','distance_m','duration_s','linear_mps','angular_rps','time_limit'}


def grounded_call(call,text):
    """Normalize spoken numeric field values, then reject any quantity absent from the transcript.

    Multiplicity matters: 'x five' cannot become coordinates (5,0) or (5,5).
    References to task IDs remain strings and are validated by plan.py.
    """
    result=copy.deepcopy(call)
    available=Counter(mentions(text))
    def visit(obj):
        if not isinstance(obj,dict):return
        for key,value in obj.items():
            if key in NUMERIC:
                if isinstance(value,str):
                    parsed=parse_number(value)
                    if parsed is not None:
                        obj[key]=value=parsed
                if isinstance(value,bool):raise ValueError('boolean quantity')
                if isinstance(value,(int,float)):
                    if available[value]<=0:raise ValueError(f'{key} not grounded in original text')
                    available[value]-=1
            elif isinstance(value,list):
                for item in value:visit(item)
    visit(result)
    if result.get('tool') in ('drive','go_to','go_to_object','distance') and any(v>0 for v in available.values()):
        raise ValueError('explicit numeric detail was omitted from proposed command')
    return result
