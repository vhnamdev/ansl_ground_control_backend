"""GET /v2/catalog: the harness tools and the planner skills, one sentence each in en, vi, ko."""
from ..harness import REGISTRY
from .text import IDX

TOOLS = {
    'get_area': ('The drawn area: size and center.', 'Khu vực đã vẽ: kích thước và tâm.', '그려진 구역의 크기와 중심.'),
    'get_robot': ('Detailed state of one robot.', 'Trạng thái chi tiết của một robot.', '로봇 한 대의 상세 상태.'),
    'get_team': ('Team list: vehicles, roles, battery, position, mission.', 'Danh sách đội: xe, vai trò, pin, vị trí, mission.',
                 '팀 목록: 기체, 역할, 배터리, 위치, 미션.'),
    'go_to': ('Proposal: a ground robot or UAV goes to a detection or a point.', 'Đề xuất: robot đi tới một phát hiện hoặc một điểm.',
              '제안: 로봇이 탐지 지점 또는 좌표로 이동.'),
    'hold': ('Proposal: a robot holds position.', 'Đề xuất: robot giữ vị trí.', '제안: 로봇 제자리 대기.'),
    'estimate_eta': ('Distance and travel time from a robot to a target.', 'Khoảng cách và thời gian từ robot tới đích.',
                     '로봇에서 목표까지 거리와 소요 시간.'),
    'survey_area': ('Proposal: a ground robot surveys an area or strip.', 'Đề xuất: robot mặt đất khảo sát một khu vực hoặc dải.',
                    '제안: 지상 로봇이 구역 또는 구간을 수색.'),
    'stop': ('Stops one robot or the whole team at once, never waits for confirmation.', 'Dừng một robot hoặc cả đội ngay, không chờ xác nhận.',
             '로봇 한 대 또는 팀 전체를 확인 없이 즉시 정지.'),
    'list_detections': ('Detections with position and confidence.', 'Các phát hiện kèm vị trí và độ tin cậy.', '위치와 신뢰도가 있는 탐지 목록.'),
    'nearest': ('Online robots ranked by ETA to a target.', 'Robot online xếp theo ETA tới đích.', '목표까지 ETA 순 온라인 로봇.'),
    'return_home': ('Proposal: a robot returns to its start point.', 'Đề xuất: robot về điểm xuất phát.', '제안: 로봇이 출발점으로 복귀.'),
    'scout_area': ('Proposal: a UAV scouts an area and the map agent grids it.', 'Đề xuất: UAV quét một khu vực, agent bản đồ dựng lưới.',
                   '제안: UAV가 구역을 정찰하고 지도 에이전트가 격자를 만듦.'),
}

SKILLS = {          # name: (tools it calls, descriptions)
    'rescue': (('scout_area', 'survey_area', 'go_to'), ('Find and reach people in the area: scout, move ground robots up, respond to detections.',
               'Tìm và tiếp cận nạn nhân trong khu vực: quét, đưa robot mặt đất tiến lên, xử lý phát hiện.',
               '구역 내 사람을 찾아 접근: 정찰, 지상 로봇 전진, 탐지 대응.')),
    'search': (('scout_area', 'survey_area'), ('Search an area with a UAV, or with ground strips when no UAV can.',
               'Tìm kiếm khu vực bằng UAV, hoặc chia dải cho robot mặt đất khi không có UAV.',
               'UAV로 구역을 수색하고, 불가능하면 지상 로봇이 구간을 나눠 수색.')),
    'explore': (('scout_area',), ('No area drawn: scout a square around the team and widen it when nothing is found.',
                'Chưa vẽ khu vực: quét hình vuông quanh đội và mở rộng khi chưa thấy gì.',
                '구역이 없으면 팀 주변 정사각형을 정찰하고, 발견이 없으면 확대.')),
    'locate': (('scout_area', 'go_to'), ('Known target: scout 60 m around it and send robots at once.',
               'Biết vị trí mục tiêu: quét 60 m quanh đó và cử robot ngay.', '목표 위치를 알면 주변 60 m를 정찰하고 즉시 로봇 파견.')),
    'respond': (('go_to',), ('Send the lowest-ETA ground robot to a target, then a supply robot after it.',
                'Cử robot mặt đất có ETA thấp nhất tới mục tiêu, rồi robot tiếp tế theo sau.',
                'ETA가 가장 짧은 지상 로봇을 목표로, 이어서 보급 로봇을 파견.')),
    'advance': (('go_to',), ('The lead ground robot drives into the area on an A* route while the UAV searches.',
                'Robot mặt đất dẫn đầu tiến vào khu vực theo đường A* trong lúc UAV tìm kiếm.',
                'UAV가 수색하는 동안 선두 지상 로봇이 A* 경로로 구역에 진입.')),
    'follow': (('go_to',), ('Other ground robots follow the lead robot along its route.', 'Các robot mặt đất khác đi theo tuyến của robot dẫn đầu.',
               '나머지 지상 로봇이 선두 로봇의 경로를 따라감.')),
    'reroute': (('go_to',), ('A new obstacle blocks a live route: propose the same trip on a fresh A* route.',
                'Vật cản mới chặn tuyến đang chạy: đề xuất lại chuyến đi trên đường A* mới.',
                '새 장애물이 경로를 막으면 새 A* 경로로 같은 이동을 다시 제안.')),
    'regroup': (('go_to',), ('Gather the ground robots at one point.', 'Tập hợp các robot mặt đất tại một điểm.', '지상 로봇을 한 지점에 집결.')),
    'recall': (('return_home',), ('Every robot returns to its start point.', 'Mọi robot về điểm xuất phát.', '모든 로봇이 출발점으로 복귀.')),
    'hold_all': (('hold',), ('Every robot holds position.', 'Mọi robot giữ vị trí.', '모든 로봇 제자리 대기.')),
    'map': ((), ('Map agent: grid from what the UAV sees, obstacles, A* routes.', 'Agent bản đồ: lưới từ vùng UAV nhìn thấy, vật cản, đường A*.',
                 '지도 에이전트: UAV가 본 영역의 격자, 장애물, A* 경로.')),
    'answer': (('get_team', 'get_robot', 'list_detections', 'nearest', 'estimate_eta'),
               ('Answer status, nearest, ETA and list questions from read-only tools.', 'Trả lời câu hỏi trạng thái, gần nhất, ETA, danh sách bằng công cụ chỉ đọc.',
                '읽기 전용 도구로 상태, 최근접, ETA, 목록 질문에 답변.')),
}


def catalog(lang):
    i = IDX.get(lang, 0)
    return dict(tools=[dict(name=t.name, description=TOOLS.get(t.name, (t.description,) * 3)[i], permission=t.permission,
                            vehicle_types=list(t.types)) for t in REGISTRY.values()],
                skills=[dict(name=n, description=d[i], tools=list(ts)) for n, (ts, d) in SKILLS.items()])
