"""Phrase pieces per language for the command model's generated training data (spec 2026-11-16 trained command
model, 3E). Written from the tool list and general language knowledge, never from the evaluation sentences. Every
object noun and colour word used for a search target is one the coordinator's maps know (tools.LABELS,
guard.LABEL_WORDS, tools.COLOUR_ALIAS)."""

LABELS = ('car', 'truck', 'bus', 'person', 'bicycle', 'motorcycle')
COLOURS = ('red', 'orange', 'yellow', 'green', 'blue', 'purple', 'brown', 'white', 'gray', 'black')

NOUN = {
    'en': {'car': ['car', 'car', 'vehicle'], 'truck': ['truck', 'truck', 'pickup'], 'bus': ['bus'],
           'person': ['person', 'person', 'man', 'woman', 'pedestrian'], 'bicycle': ['bicycle', 'bike', 'bike'],
           'motorcycle': ['motorcycle', 'motorbike']},
    'vi': {'car': ['xe ô tô', 'ô tô', 'xe hơi', 'xe con', 'oto'], 'truck': ['xe tải', 'xe tải', 'xe bán tải'],
           'bus': ['xe buýt', 'xe buýt', 'xe bus'], 'person': ['người', 'người', 'người đi bộ'],
           'bicycle': ['xe đạp'], 'motorcycle': ['xe máy']},
    'ko': {'car': ['자동차', '차', '승용차'], 'truck': ['트럭', '트럭', '화물차'], 'bus': ['버스'],
           'person': ['사람', '사람', '보행자', '남자', '여자'], 'bicycle': ['자전거'], 'motorcycle': ['오토바이']},
}
# people named by who they are (dev round 1): the assembler maps them to person
PERSON_REF = {'en': ['my friend', 'friend', 'guy', 'girl', 'boy', 'kid', 'lady'],
              'vi': ['cô ấy', 'anh ấy', 'bạn ấy', 'em bé', 'cô gái', 'chàng trai'],
              'ko': ['친구', '아이', '아저씨', '학생', '그 사람']}
COLOUR = {
    'en': {'red': ['red'], 'orange': ['orange'], 'yellow': ['yellow'], 'green': ['green'], 'blue': ['blue'],
           'purple': ['purple'], 'brown': ['brown'], 'white': ['white'], 'gray': ['gray', 'grey', 'silver'],
           'black': ['black']},
    'vi': {'red': ['đỏ'], 'orange': ['cam'], 'yellow': ['vàng'], 'green': ['xanh lá', 'xanh lá cây'],
           'blue': ['xanh dương', 'xanh dương', 'xanh'], 'purple': ['tím'], 'brown': ['nâu'], 'white': ['trắng'],
           'gray': ['xám', 'bạc'], 'black': ['đen']},
    'ko': {'red': ['빨간', '빨간색'], 'orange': ['주황색'], 'yellow': ['노란', '노란색'], 'green': ['초록색', '녹색'],
           'blue': ['파란', '파란색'], 'purple': ['보라색'], 'brown': ['갈색'], 'white': ['흰', '하얀', '흰색'],
           'gray': ['회색', '은색'], 'black': ['검은', '까만', '검은색']},
}
# objects the robot cannot search for (validation refuses them with its reason)
UNKNOWN = {'en': ['dog', 'cat', 'tree', 'bench', 'chair', 'horse', 'trash can', 'bird', 'backpack', 'traffic cone'],
           'vi': ['con chó', 'con mèo', 'cái cây', 'cái ghế', 'thùng rác', 'con ngựa', 'cái ba lô', 'con chim'],
           'ko': ['강아지', '고양이', '나무', '벤치', '의자', '쓰레기통', '가방', '새']}
# landmark words that are not search targets
PLACE = {'en': ['the building', 'the tree', 'the gate', 'the entrance', 'the fence', 'the parking lot'],
         'vi': ['tòa nhà', 'cái cây', 'cổng', 'hàng rào', 'bãi đỗ xe'],
         'ko': ['건물', '나무', '정문', '울타리', '주차장']}

PRE = {'en': ['', '', '', 'please ', 'hey, ', 'okay, ', 'robot, ', 'alright, ', 'now '],
       'vi': ['', '', '', 'bạn ơi, ', 'này, ', 'làm ơn ', 'robot ơi, ', 'ê, ', 'giờ '],
       'ko': ['', '', '', '로봇아, ', '저기, ', '지금 ', '자, ']}
POST = {'en': ['', '', '', ' please', ' for me', ' now', ' quickly', ' around here', ' if you can'],
        'vi': ['', '', ' nhé', ' nha', ' đi', ' giúp mình', ' ngay', ' quanh đây', ' với'],
        'ko': ['']}

FIND_VERB = {'en': ['find', 'find', 'look for', 'search for', 'locate', 'spot', 'track down', 'go find',
                    'try to find', 'help me find', 'see if you can find', 'can you find', 'could you look for',
                    'I need you to find', 'go and look for'],
             'vi': ['tìm', 'tìm', 'tìm giúp mình', 'tìm cho tôi', 'hãy tìm', 'đi tìm', 'kiếm', 'tìm thử',
                    'tìm kiếm', 'bạn tìm', 'đi kiếm'],
             'ko': ['찾아줘', '찾아', '찾아봐', '찾아 주세요', '좀 찾아줘', '찾아 줄래', '찾아봐 줘', '찾아라',
                    '찾아 줄 수 있어?', '찾아줄 수 있을까?', '찾아 줄 수 있니?']}
# 'check whether there is X' requests: a find (dev round 1)
CHECK = {'en': ['check whether there is {} around', 'see if there is {} nearby', 'check if {} is anywhere here',
                'go and check for {}'],
         'vi': ['xem thử quanh đây có {} không', 'kiểm tra xem có {} gần đây không', 'đi xem có {} không'],
         'ko': ['근처에 {}{I} 있는지 봐 줘', '여기 {}{I} 있는지 확인해', '주변에 {}{I} 있나 확인해 봐']}
# a person described first, then a pronoun (dev round 1): '{c}' colour slot, '{p}' the referent
DESCRIBED = {'en': ['{p} is wearing {c}, can you find {r}', '{p} has a {c} jacket on, please look for {r}',
                    '{p} in {c} is lost, go find {r}'],
             'vi': ['{p} mặc áo {c}, tìm giúp mình {r}', '{p} đang mặc đồ {c}, bạn tìm {r} nhé'],
             'ko': ['{p}{I} {c} 옷을 입고 있어, 찾아줄래?', '{c} 옷 입은 {p}{O} 찾아줘']}
PRONOUN = {'en': ['her', 'him', 'them'], 'vi': ['cô ấy', 'anh ấy', 'bạn ấy'], 'ko': ['']}
# Korean sequencing endings after the objects + object particle
KO_THEN = ['찾고', '찾은 다음', '찾으면', '찾아서', '찾고 나서', '찾은 후에']
EN_AND = [' and ', ' and ', ', ', ' as well as ', ' plus ']
EN_THEN = [', then ', ' and then ', ' then ', ', after that ', ', and then ', ' and after that ']
VI_AND = [' và ', ' và ', ' với ', ', ']
VI_THEN = [' rồi ', ', rồi ', ' sau đó ', ', xong thì ', ' xong rồi ', ', sau đó ']

GO_TO = {'en': ['go to {}', 'drive to {}', 'head to {}', 'come back to {}', 'return to {}', 'move to the point {}',
                'go to position {}', 'navigate to {}', 'drive over to {}', 'go to coordinates {}'],
         'vi': ['đi đến {}', 'đi tới điểm {}', 'về {}', 'quay về {}', 'chạy tới tọa độ {}', 'di chuyển đến {}',
                'đi về điểm {}', 'chạy đến {}'],
         'ko': ['{}{R} 가줘', '{} 좌표로 이동해', '{} 위치로 가', '{}{R} 돌아와', '{}{R} 이동해 줘', '{} 지점으로 가']}
GO_IT = {'en': ['go to it', 'drive over to it', 'head over there', 'move next to it', 'go to where it is',
                'approach it', 'go there', 'drive up to it', 'get close to it'],
         'vi': ['đi tới chỗ nó', 'chạy lại chỗ đó', 'đến gần nó', 'lại gần nó', 'đi đến đó', 'chạy tới chỗ nó'],
         'ko': ['그쪽으로 가', '거기로 가줘', '그 앞으로 가', '가까이 가 봐', '그 옆으로 가', '거기까지 가']}
GO_OBJ = {'en': ['go to object {}', 'drive to object number {}', 'head over to object {}', 'move to object #{}'],
          'vi': ['đi đến vật số {}', 'tới vật {}', 'chạy đến vật số {}', 'di chuyển tới vật {}'],
          'ko': ['{}번 물체로 가', '{}번으로 가줘', '{}번 물체 쪽으로 이동해']}
DIST_IT = {'en': ['measure the distance between them', 'tell me how far apart they are', 'how far apart are they',
                  'tell me the distance between the two', 'check the distance between them'],
           'vi': ['đo khoảng cách giữa chúng', 'cho mình biết chúng cách nhau bao xa', 'xem hai cái cách nhau bao xa',
                  'tính khoảng cách giữa hai cái'],
           'ko': ['둘 사이 거리를 알려줘', '두 개가 얼마나 떨어져 있는지 알려줘', '둘 사이 거리를 재 줘']}
DIST_OBJ = {'en': ['how far is object {} from object {}', 'distance between object {} and object {}',
                   'how far apart are objects {} and {}', 'tell me the distance from object {} to object {}'],
            'vi': ['khoảng cách giữa vật {} và vật {} là bao nhiêu', 'vật số {} cách vật số {} bao xa',
                   'đo khoảng cách từ vật {} tới vật {}'],
            'ko': ['{}번과 {}번 물체 사이 거리는?', '{}번 물체랑 {}번 물체가 얼마나 떨어져 있어?',
                   '{}번에서 {}번까지 거리 알려줘']}
EXPLORE = {'en': ['explore the area', 'explore around here', 'go explore for a while', 'explore a little',
                  'roam around and explore', 'explore this place'],
           'vi': ['khám phá khu vực này', 'đi khám phá xung quanh', 'thăm dò khu này', 'khám phá một lúc',
                  'đi một vòng khám phá'],
           'ko': ['주변을 탐색해', '이 근처를 탐색해 줘', '탐험해 봐', '돌아다니면서 탐색해', '주변 좀 탐색해']}
EXPLORE_WHILE = {'en': ['explore and also look for {}', 'explore the area while searching for {}',
                        'explore around and find {}'],
                 'vi': ['khám phá xung quanh và tìm {}', 'vừa khám phá vừa tìm {}', 'đi khám phá rồi tìm luôn {}'],
                 'ko': ['주변을 탐색하면서 {}{O} 찾아줘', '탐색하면서 {}{O} 좀 찾아봐', '이 근처를 탐색하고 {}{O} 찾아']}
LIST = {'en': ['tell me what is on the map', 'list everything you found', 'report what you see',
               'tell me what you found', 'give me a list of what you have seen', 'report the map contents'],
        'vi': ['cho mình biết trên bản đồ có gì', 'liệt kê những gì đã thấy', 'báo lại những gì tìm được',
               'kể ra những vật đã thấy', 'liệt kê các vật trên bản đồ'],
        'ko': ['지도에 뭐가 있는지 알려줘', '찾은 것들 알려줘', '본 것을 보고해', '지금까지 찾은 걸 말해줘',
               '지도에 있는 것들 알려줘']}
LIST_ALONE = {'en': ["what's on the map right now?", 'what have you seen so far?', 'list all objects',
                     'what is on the map?'],
              'vi': ['bản đồ có gì rồi?', 'đến giờ bạn thấy những gì?', 'trên bản đồ bây giờ có gì?'],
              'ko': ['지도에 뭐가 있어?', '지금까지 뭐 봤어?', '지도에 뭐 있는지 말해 봐']}
STATUS = {'en': ['how are you doing?', 'status report', "what's your status?", 'what are you doing right now?',
                 'how is it going?', 'give me a status update', 'how is the search going?', 'are you busy?',
                 'what is your current task?'],
          'vi': ['bạn đang làm gì thế?', 'tình hình thế nào rồi?', 'báo cáo tình trạng đi', 'đang làm tới đâu rồi?'],
          'ko': ['지금 뭐 하고 있어?', '상태 알려줘', '잘 되고 있어?', '진행 상황 알려줘']}
STOP = {'en': ['stop everything', 'halt', 'stop right now', 'freeze', 'abort all tasks', 'stop all tasks',
               'stop, stop', 'emergency stop'],
        'vi': ['dừng lại', 'dừng hết lại', 'thôi dừng đi', 'đứng lại', 'dừng mọi việc', 'dừng ngay'],
        'ko': ['멈춰', '정지', '다 멈춰', '그만', '모두 정지해', '당장 멈춰']}
CANCEL = {'en': ['forget about {}', 'cancel the search for {}', 'stop looking for {}', 'never mind {}',
                 'no need to look for {} anymore', 'drop {}'],
          'vi': ['bỏ qua {}', 'thôi không cần tìm {} nữa', 'hủy tìm {}', 'khỏi tìm {}', 'đừng tìm {} nữa'],
          'ko': ['{}{T} 찾지 마', '{}{T} 신경 쓰지 마', '{} 찾는 거 취소해', '{}{T} 그만 찾아', '{} 안 찾아도 돼']}
ASK = {'en': ['did you find {} yet?', 'is {} still there?', 'have you seen {}?', 'where is {}?',
              'did you see {} anywhere?', 'is {} close to you?'],
       'vi': ['bạn tìm thấy {} chưa?', '{} còn ở đó không?', '{} ở đâu vậy?', 'bạn có thấy {} không?',
              'đã thấy {} chưa?'],
       'ko': ['{}{O} 찾았어?', '{}{T} 아직 거기 있어?', '{}{T} 어디 있어?', '{}{O} 봤어?', '{} 근처에 있어?']}
CHAT = {'en': ['which objects can you recognise?', 'what are you able to detect?', 'what things do you know?',
               'hello there', 'thanks a lot', 'tell me something funny', "what's your name?",
               'how is the weather today?', 'you are doing great', 'good morning robot', 'who built you?',
               'are you tired?', 'nice work'],
        'vi': ['bạn nhận diện được vật gì', 'bạn biết những vật nào', 'bạn phát hiện được cái gì', 'xin chào bạn', 'cảm ơn nhiều nhé', 'kể chuyện cười đi', 'bạn tên là gì?', 'hôm nay trời thế nào?',
               'giỏi lắm', 'chào buổi sáng', 'ai tạo ra bạn vậy?', 'bạn có mệt không?'],
        'ko': ['뭘 인식할 수 있어?', '어떤 물체를 알아볼 수 있어?', '안녕하세요', '고마워', '재밌는 얘기 해줘', '이름이 뭐야?', '오늘 날씨 어때?', '잘했어',
               '좋은 아침', '누가 너를 만들었어?', '피곤해?']}
ABILITY = {'en': ['pick up the box', 'take a photo of the street', 'open the door', 'call my mom',
                  'play some music', 'carry this bag for me', 'turn on the lights', 'fly up and look around',
                  'clean the floor'],
           'vi': ['nhặt cái hộp lên', 'chụp ảnh con đường đi', 'mở cửa ra', 'gọi cho mẹ tôi', 'bật nhạc lên',
                  'mang cái túi này giúp tôi', 'bật đèn lên', 'lau sàn đi'],
           'ko': ['상자 좀 들어줘', '사진 찍어줘', '문 열어줘', '엄마한테 전화해', '음악 틀어줘', '이 가방 좀 들어줘',
                  '불 켜줘', '바닥 청소해']}
REL = {'en': ['near', 'next to', 'beside', 'behind', 'in front of', 'close to', 'by'],
       'vi': ['gần', 'cạnh', 'bên cạnh', 'phía sau', 'phía trước', 'gần chỗ'],
       'ko': ['옆에 있는', '근처에 있는', '뒤에 있는', '앞에 있는']}
NEG = {'en': 'minus ', 'vi': 'âm ', 'ko': '마이너스 '}
