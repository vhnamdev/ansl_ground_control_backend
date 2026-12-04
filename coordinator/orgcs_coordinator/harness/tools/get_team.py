from ..registry import PROPOSE, READ, STOP, GROUND, ToolError, Tool  # noqa: F401

KEYS = ('robot_id', 'vehicle_type', 'role', 'online', 'mode', 'armed', 'battery_pct', 'lat', 'lon', 'mission_state')


def run(st, args):
    return dict(robots=[{k: r[k] for k in KEYS} for r in st.robots.values()])


TOOL = Tool('get_team', 'Team list: vehicles, roles, mode, battery, position, running mission.', {'type': 'object'},
            READ, run, phrases=dict(
                vi=['trạng thái đội', 'tình hình cả đội thế nào', 'báo cáo trạng thái {TEAM}', 'đội đang làm gì'],
                en=['team status', 'how is the team', 'report status of {TEAM}', 'what is the team doing'],
                ko=['팀 상태', '팀 상황 알려줘', '{TEAM} 상태 보고', '팀이 뭐 하고 있어']))
