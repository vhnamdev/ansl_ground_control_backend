"""Extra phrases for NLU v2 (2026-11-21), written from the error classes of v1 on the opened set 7 (typos, Korean stop,
out-of-scope motion, task-level negation, cancel by activity, status / distance wording, 'someone', object numbers,
spoken coordinates, explore wording). Paraphrased by hand; set 7 sentences themselves are filtered out by the
generator (eval/data/*.jsonl). v2 is evaluated on a new sealed set 8, never on set 7."""

STOP = {'en': ['hold up', 'wait, stop', 'whoa, stop right there', 'freeze right there', 'hold it', 'stop moving',
               'halt now', 'emergency stop', 'stop stop stop', 'please stop the robot'],
        'vi': ['đứng lại đã', 'khoan, dừng lại', 'thôi đừng chạy nữa', 'dừng chút đã', 'dừng ngay đi', 'đứng im',
               'khoan đã, đứng lại', 'dung lai'],
        'ko': ['잠깐 멈춰', '서', '거기 서', '멈춰 봐', '스톱', '그만 가', '정지', '일단 서', '움직이지 말고 서 있어',
               '잠깐 서 줘']}
STATUS = {'en': ['what are you up to?', 'are you ok?', 'how is it going?', 'any problems?', "what's your current task?",
                 'what are you working on?', 'is everything fine?', 'give me an update'],
          'vi': ['em đang làm gì vậy', 'xe ổn không', 'có vấn đề gì không', 'đang làm nhiệm vụ gì thế',
                 'tình hình sao rồi', 'mọi thứ ổn chứ'],
          'ko': ['너 괜찮니?', '문제 없어?', '지금 뭐 하는 중이야?', '상태 어때?', '무슨 일 하고 있어?', '다 괜찮아?']}
REFUSE_MOTION = {'en': ['fly up', 'jump over the wall', 'climb the stairs', 'swim across the lake',
                        'take off and hover', 'go up to the second floor', 'teleport to the kitchen', 'fly to the roof',
                        'open the door and go out', 'dive into the water'],
                 'vi': ['bay lên trời', 'nhảy qua tường', 'leo cầu thang', 'bơi qua hồ', 'cất cánh đi',
                        'lên tầng hai', 'bay lên mái nhà', 'mở cửa ra ngoài'],
                 'ko': ['하늘로 날아가', '벽을 뛰어넘어', '계단 올라가', '수영해서 건너가', '이륙해', '이 층으로 올라가',
                        '지붕으로 날아가']}
# task-level negation: {o} = the refused object (plain words, not tagged), then the action that remains
TASK_NEG = {'en': [("forget about looking for the {o}, just explore", 'explore'),
                   ("no need to find the {o} anymore, explore instead", 'explore'),
                   ("skip the {o}, explore the area", 'explore'),
                   ("don't search for the {o}; go to {xy}", 'go_to'),
                   ("never mind finding the {o}, head to {xy}", 'go_to')],
            'vi': [("không cần tìm {o} nữa, khám phá xung quanh đi", 'explore'),
                   ("thôi khỏi tìm {o}, đi khám phá thôi", 'explore'),
                   ("bỏ qua {o}, đi tới {xy}", 'go_to'),
                   ("đừng tìm {o} nữa, tới {xy} đi", 'go_to')],
            'ko': [("{o} 찾지 말고 그냥 탐색해", 'explore'),
                   ("{o}는 됐고 주변 탐색만 해", 'explore'),
                   ("{o} 찾지 말고 {xy}로 가", 'go_to')]}
CANCEL_ACT = {'en': {'explore': ['cancel the exploring', 'never mind the exploration, cancel it',
                                 'drop the explore task', 'call off the survey'],
                     'go_to': ['forget the trip to that point, cancel it', 'cancel going to that point',
                               'drop the go to task', 'no need to go there anymore, cancel that']},
              'vi': {'explore': ['hủy việc khám phá đi', 'không cần khám phá nữa, hủy nhé', 'bỏ nhiệm vụ khám phá'],
                     'go_to': ['không cần tới điểm kia nữa, hủy nhé', 'bỏ nhiệm vụ đi tới điểm đó',
                               'hủy việc đi tới chỗ đó']},
              'ko': {'explore': ['탐색 작업 취소해', '탐색은 그만하고 취소해 줘', '탐색 임무 취소'],
                     'go_to': ['그 지점으로 가는 거 취소해', '거기 가는 건 취소해 줘', '이동 작업 취소해']}}
# {p} is the person word, tagged LABEL
PERSON_ANY = {'en': [('find {p} for me', ['someone', 'somebody', 'anyone']),
                     ('is {p} around? find them', ['anybody', 'anyone', 'someone']),
                     ('look for {p}', ['someone', 'a person', 'anybody'])],
              'vi': [('có {p} ở quanh đây không, tìm thử', ['ai', 'người nào']),
                     ('tìm xem có {p} không', ['ai', 'người nào', 'người'])],
              'ko': [('{p} 있는지 찾아봐', ['누가', '사람', '누구']),
                     ('{p} 있으면 찾아 줘', ['사람', '누가'])]}
DISTANCE = {'en': ["what's the distance between {} and {}?", 'how far is {} from {}?',
                   'how far apart are {} and {}?', 'tell me the distance from {} to {}'],
            'vi': ['{} cách {} bao xa?', 'khoảng cách giữa {} và {} là bao nhiêu?', 'từ {} tới {} bao nhiêu mét?'],
            'ko': ['{}{rang} {}{I} 얼마나 떨어져 있어?', '{}에서 {}까지 거리가 얼마야?']}
GOTO_OBJ = {'en': ['drive over to the thing you found earlier, number {n}', 'head to the object numbered {n}',
                   'go back to number {n}', 'take me to object {n}', 'move next to item {n}'],
            'vi': ['đi tới vật số {n}', 'quay lại chỗ vật số {n} nhé', 'tới chỗ đối tượng {n}'],
            'ko': ['{n}번 물체로 가', '아까 찾은 {n}번으로 가 줘', '{n}번 쪽으로 이동해']}
GOTO_WORDS = {'en': ['go to x equals {x}, y equals {y}', 'drive to x {x} and y {y}'],
              'vi': ['di chuyển đến x bằng {x}, y bằng {y} nhé', 'đi tới tọa độ x là {x}, y là {y}'],
              'ko': ['x {x}, y {y} 좌표로 가', 'x는 {x}, y는 {y}인 곳으로 가']}
EXPLORE = {'en': ['do a lap and survey the place', 'take a tour and map it', 'roam around and scan the area'],
           'vi': ['đi một vòng khảo sát giúp anh', 'chạy vòng quanh thăm dò khu này', 'đi dạo một vòng quét bản đồ'],
           'ko': ['한 바퀴 돌면서 살펴봐', '주변 한 바퀴 돌아서 지도 만들어', '돌아다니면서 탐색해']}
