"""Reply templates in vi / en / ko (no generated text)."""
T = {
    'stop': ('Stopping all robots.', 'Dừng tất cả robot.', '모든 로봇을 정지합니다.'),
    'proposal': ('Proposed: {summary}. Press Send to confirm.', 'Đề xuất: {summary}. Bấm Gửi để xác nhận.',
                 '제안: {summary}. 전송을 눌러 확인하세요.'),
    'readonly': ('{summary}', '{summary}', '{summary}'),
    'yes': ('Confirmed.', 'Đã xác nhận.', '확인했어요.'),
    'no': ('Cancelled.', 'Đã hủy.', '취소했어요.'),
    'nothing_pending': ('There is nothing waiting for confirmation.', 'Hiện không có lệnh nào chờ xác nhận.',
                        '확인할 명령이 없어요.'),
    'chat': ('I only take team commands: scout, go to, hold, return home, status, rescue, regroup, recall.',
             'Mình chỉ nhận lệnh cho đội: trinh sát, đi tới, giữ vị trí, về nhà, trạng thái, giải cứu, tập hợp, thu hồi.',
             '팀 명령만 받아요: 정찰, 이동, 대기, 복귀, 상태, 구조, 집결, 회수.'),
    'clarify': ('I did not understand. Please rephrase, for example "uav-001 scout the area".',
                'Mình chưa hiểu. Bạn nói lại giúp, ví dụ "uav-001 trinh sát khu này".',
                '잘 이해하지 못했어요. 예: "uav-001 이 구역 정찰해".'),
    'need_robot': ('Which robot? Give an id, a role or a vehicle type.', 'Robot nào? Hãy nêu mã, vai hoặc loại xe.',
                   '어떤 로봇인가요? ID, 역할 또는 기종을 알려 주세요.'),
    'ambiguous_robot': ('That could be {options}. Which one?', 'Có thể là {options}. Bạn muốn robot nào?',
                        '{options} 중 어느 로봇인가요?'),
    'unknown_robot': ('There is no such robot in the team ({robot}).', 'Không có robot đó trong đội ({robot}).',
                      '팀에 그런 로봇이 없어요 ({robot}).'),
    'not_allowed': ('{robot} ({vtype}) cannot do {tool}.', '{robot} ({vtype}) không làm được {tool}.',
                    '{robot} ({vtype})는 {tool}을(를) 할 수 없어요.'),
    'need_area': ('Draw the area on the map first.', 'Hãy vẽ khu vực trên bản đồ trước.',
                  '먼저 지도에서 구역을 그려 주세요.'),
    'need_target': ('Where to? Give a detection id or a lat,lon point.', 'Đi đâu? Hãy nêu mã phát hiện hoặc điểm lat,lon.',
                    '어디로 갈까요? 탐지 ID 또는 lat,lon 좌표를 알려 주세요.'),
    'bad_target': ('I could not resolve that target to a known detection or a valid lat,lon point.',
                   'Mình không xác định được đích đó (phát hiện đã biết hoặc điểm lat,lon hợp lệ).',
                   '그 목표를 알려진 탐지나 올바른 lat,lon 좌표로 확인할 수 없어요.'),
    'ambiguous_target': ('Several detections match: {options}. Which one?', 'Có nhiều phát hiện phù hợp: {options}. Chọn cái nào?',
                         '여러 탐지가 일치해요: {options}. 어느 것인가요?'),
    'need_point': ('Where should they gather? Give a lat,lon point or a detection id.',
                   'Tập hợp ở đâu? Hãy nêu điểm lat,lon hoặc mã phát hiện.', '어디에 집결할까요? lat,lon 또는 탐지 ID를 알려 주세요.'),
    'no_scout': ('There is no scout UAV in the team.', 'Đội không có UAV trinh sát.', '팀에 정찰 UAV가 없어요.'),
    'ambiguous_scout': ('More than one scout UAV; name one.', 'Có nhiều UAV trinh sát; hãy chọn một.',
                        '정찰 UAV가 여러 대예요. 하나를 지정해 주세요.'),
    'no_responders': ('No supply or approach robot in the team.', 'Đội không có robot tiếp tế hoặc tiếp cận.',
                      '팀에 보급/접근 로봇이 없어요.'),
    'no_ground': ('No ground robot in the team.', 'Đội không có robot mặt đất.', '팀에 지상 로봇이 없어요.'),
    'empty_team': ('The team is empty.', 'Đội đang trống.', '팀이 비어 있어요.'),
    'unknown_tool': ('Unknown tool {tool}.', 'Không có công cụ {tool}.', '{tool} 도구는 없어요.'),
    'bad_plan': ('The plan is invalid.', 'Kế hoạch không hợp lệ.', '계획이 올바르지 않아요.'),
    'dup': ('Two tasks share the id {id}.', 'Hai việc trùng mã {id}.', '작업 ID {id}가 겹쳐요.'),
    'ref': ('Task {id} waits for unknown task {ref}.', 'Việc {id} chờ việc không có {ref}.',
            '작업 {id}가 없는 작업 {ref}를 기다려요.'),
    'cycle': ('The tasks wait for each other in a loop.', 'Các việc chờ nhau thành vòng.', '작업들이 서로를 기다려요.'),
    'no_detection': ('No detection yet. Give a lat,lon point instead.', 'Chưa có phát hiện nào. Hãy nêu điểm lat,lon.',
                     '아직 탐지가 없어요. lat,lon 좌표를 알려 주세요.'),
    'status': ('Status of {who} (read-only information, nothing is sent to the robots).',
               'Trạng thái {who} (chỉ xem thông tin, không điều khiển robot).',
               '{who} 상태 (정보 조회 전용, 로봇을 제어하지 않아요).'),
}
ACT = {'scout_area': ('{r} scouts the area', '{r} quét khu vực', '{r} 구역 정찰'),
       'go_to': ('{r} goes to {t}', '{r} đi tới {t}', '{r} {t}(으)로 이동'),
       'hold': ('{r} holds position', '{r} giữ vị trí', '{r} 제자리 대기'),
       'return_home': ('{r} returns to launch', '{r} về điểm xuất phát', '{r} 출발점으로 복귀'),
       'status': ('{r} status', 'trạng thái {r}', '{r} 상태'),
       'list_detections': ('list detections', 'liệt kê phát hiện', '탐지 목록'),
       'takeoff': ('{r} takes off', '{r} cất cánh', '{r} 이륙'),
       'land': ('{r} lands', '{r} hạ cánh', '{r} 착륙'),
       'pause_mission': ('{r} pauses its mission', '{r} tạm dừng nhiệm vụ', '{r} 임무 일시정지'),
       'resume_mission': ('{r} resumes its mission', '{r} tiếp tục nhiệm vụ', '{r} 임무 재개'),
       'orbit': ('{r} circles {t}', '{r} bay vòng quanh {t}', '{r} {t} 주위 선회'),
       'spiral_search': ('{r} spiral-searches around {t}', '{r} tìm kiếm xoắn ốc quanh {t}', '{r} {t} 주변 나선형 수색'),
       'patrol': ('{r} patrols the area boundary', '{r} tuần tra viền khu vực', '{r} 구역 경계 순찰'),
       'deliver': ('{r} delivers supplies to {t}', '{r} mang đồ tiếp tế tới {t}', '{r} {t}에게 보급품 전달')}


def describe(tasks, lang='en'):
    out = []
    for t in tasks:
        tgt = str((t.get('args') or {}).get('target', ''))
        k, _, v = tgt.partition(':')
        tgt = v if k == 'detection' else ({'vi': 'điểm ', 'ko': '좌표 '}.get(lang, 'point ') + v if v else tgt)
        out.append(ACT[t['tool']][IDX.get(lang, 0)].format(r=t.get('robot_id', ''), t=tgt))
    return '; '.join(out)
IDX = {'en': 0, 'vi': 1, 'ko': 2}


def reply(key, lang='en', **kw):
    return T[key][IDX.get(lang, 0)].format(**kw)
