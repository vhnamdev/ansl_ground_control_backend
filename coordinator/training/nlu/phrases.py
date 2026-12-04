"""Authored phrases for the unified NLU generator (plan 2026-11-20 Task 1): driving commands with optional numbers,
confirmation replies, ambiguous requests and negation. Written for training only; never copied from a test set."""

DRIVE = {
    'en': {'forward': ['go forward', 'move forward', 'drive ahead', 'go straight', 'move ahead', 'advance',
                       'roll forward', 'head straight', 'keep going straight', 'drive forward'],
           'left': ['turn left', 'go left', 'steer left', 'take a left', 'bear left', 'veer left', 'swing left'],
           'right': ['turn right', 'go right', 'steer right', 'take a right', 'bear right', 'veer right',
                     'swing right'],
           'reverse': ['back up', 'reverse', 'go backward', 'move back', 'drive backwards', 'back off',
                       'roll back'],
           'faster': ['speed up', 'go faster', 'drive faster', 'increase your speed', 'pick up the pace',
                      'move quicker'],
           'slower': ['slow down', 'go slower', 'drive slower', 'reduce your speed', 'ease off', 'take it slow']},
    'vi': {'forward': ['tiến lên', 'đi thẳng', 'chạy về phía trước', 'tiến tới', 'đi tới trước', 'chạy thẳng'],
           'left': ['rẽ trái', 'quẹo trái', 'sang trái', 'đánh lái sang trái', 'queo trai', 'ngoặt trái'],
           'right': ['rẽ phải', 'quẹo phải', 'sang phải', 'đánh lái sang phải', 'ngoặt phải'],
           'reverse': ['lùi lại', 'lùi xe', 'chạy lùi', 'đi lùi', 'lùi về sau'],
           'faster': ['tăng tốc', 'chạy nhanh hơn', 'đi nhanh lên', 'nhanh lên', 'tăng tốc độ'],
           'slower': ['giảm tốc', 'chạy chậm lại', 'đi chậm thôi', 'chậm lại', 'giảm tốc độ']},
    'ko': {'forward': ['앞으로 가', '직진해', '전진해', '앞으로 이동해', '똑바로 가'],
           'left': ['왼쪽으로 돌아', '좌회전해', '왼쪽으로 가', '왼쪽으로 꺾어'],
           'right': ['오른쪽으로 돌아', '우회전해', '오른쪽으로 가', '오른쪽으로 꺾어'],
           'reverse': ['뒤로 가', '후진해', '뒤로 물러나', '뒤로 이동해'],
           'faster': ['속도를 올려', '더 빨리 가', '빨리 달려', '속도 높여'],
           'slower': ['속도를 줄여', '천천히 가', '속도 낮춰', '느리게 가']},
}
# which number slots fit which direction
NUMBER_SLOTS = {'forward': ('DIST', 'DUR', 'SPEED'), 'reverse': ('DIST', 'DUR', 'SPEED'), 'left': ('DUR',),
                'right': ('DUR',), 'faster': ('SPEED',), 'slower': ('SPEED',)}
# number phrase templates: {n} is the tagged number, the rest is context; 'pre' = before the verb phrase
NUMBER = {
    'en': {'DIST': [('post', '{n} meters'), ('post', '{n} m'), ('post', 'about {n} metres'), ('post', 'for {n} meters')],
           'DUR': [('post', 'for {n} seconds'), ('post', 'for {n} s'), ('post', 'for {n} secs')],
           'SPEED': [('post', 'at {n} m/s'), ('post', 'to {n} meters per second'), ('post', 'at {n} meters per second')]},
    'vi': {'DIST': [('post', '{n} mét'), ('post', 'khoảng {n} mét'), ('post', '{n} m')],
           'DUR': [('post', 'trong {n} giây'), ('post', '{n} giây')],
           'SPEED': [('post', 'với tốc độ {n} m/s'), ('post', 'lên {n} mét một giây')]},
    'ko': {'DIST': [('pre', '{n}미터 '), ('pre', '{n} 미터 '), ('pre', '{n}m ')],
           'DUR': [('pre', '{n}초 동안 '), ('pre', '{n}초간 ')],
           'SPEED': [('pre', '초속 {n}미터로 '), ('pre', '{n}m/s로 ')]},
}
NUMBER_WORDS = {
    'en': {1: 'one', 2: 'two', 3: 'three', 4: 'four', 5: 'five', 6: 'six', 7: 'seven', 8: 'eight', 9: 'nine',
           10: 'ten'},
    'vi': {1: 'một', 2: 'hai', 3: 'ba', 4: 'bốn', 5: 'năm', 6: 'sáu', 7: 'bảy', 8: 'tám', 9: 'chín', 10: 'mười'},
    'ko': {1: '일', 2: '이', 3: '삼', 4: '사', 5: '오', 6: '육', 7: '칠', 8: '팔', 9: '구', 10: '십'},
}
PREFIX = {'en': ['', '', 'please ', 'can you ', 'could you ', 'hey robot, ', 'ok, ', 'now '],
          'vi': ['', '', 'xe ơi ', 'bạn ', 'hãy ', 'làm ơn ', 'giờ '],
          'ko': ['', '', '로봇아 ', '이제 ', '지금 ']}
SUFFIX = {'en': ['', '', ' please', ' now', ' a bit', ' a little'],
          'vi': ['', '', ' đi', ' nhé', ' giúp tôi', ' một chút', ' nha'],
          'ko': ['', '', ' 줘', ' 주세요', ' 줄래']}

YES = {'en': ['yes', 'yeah', 'yes please', 'correct', "that's right", 'go ahead', 'ok', 'sure', 'confirm', 'yep',
              'right', 'affirmative'],
       'vi': ['có', 'ừ', 'đúng rồi', 'đồng ý', 'làm đi', 'ok', 'vâng', 'được', 'chuẩn rồi', 'ừ đúng'],
       'ko': ['네', '응', '맞아', '그래', '좋아', '맞아요', '확인', '예', '그렇게 해']}
NO = {'en': ['no', 'nope', 'cancel that', 'no thanks', 'wrong', 'not that', 'negative', "that's wrong",
             "no, don't"],
      'vi': ['không', 'không phải', 'sai rồi', 'hủy đi', 'đừng', 'không đúng', 'không làm'],
      'ko': ['아니', '아니요', '아니야', '취소해', '하지 마', '틀렸어', '그거 아니야']}
CLARIFY = {'en': ['go there', 'that one', 'move it', 'go over there', 'the thing', 'um', 'do the same as before',
                  'follow that', 'go to it', 'over there', 'you know what to do', 'the usual'],
           'vi': ['đi tới đó', 'cái kia', 'làm lại đi', 'qua bên đó', 'cái đó', 'ờ', 'đi theo nó', 'chỗ kia',
                  'như lúc nãy'],
           'ko': ['저기로 가', '그거', '다시 해', '거기', '저것 좀', '음', '따라가', '아까처럼 해']}
# negation: the first action is refused, the second is what remains
NEG_EN = ["don't {a}, {b}", 'do not {a}; {b} instead', '{b}, not {a}', 'no, not {a}. {b}', 'never mind {a}, {b}']
NEG_VI =['đừng {a}, {b}', 'không {a} nữa, {b}', '{b} chứ đừng {a}', 'khỏi {a}, {b}']
NEG_KO_NOUN = {'forward': '앞', 'left': '왼쪽', 'right': '오른쪽', 'reverse': '뒤'}
EXPLORE = {'en': ['explore the area', 'look around', 'survey the room'],
           'vi': ['khám phá khu vực', 'đi khảo sát xung quanh', 'khám phá xung quanh'],
           'ko': ['주변을 탐색해', '주위를 둘러봐', '이 공간을 탐색해']}
