"""Contrastive context examples for EN/VI/KO command recognition, never a runtime keyword filter.

Training and validation use different context frames, verbs and noise transforms.
Each frame is paired with several actions so action words alone cannot determine kind.
"""
import argparse
import json
import random
from pathlib import Path
from eval.nlu.generate import render

VERBS = {
 'train': {
  'en': {'left': ['turn left', 'steer left'], 'right': ['turn right', 'steer right'],
         'forward': ['go forward', 'drive ahead'], 'reverse': ['back up', 'move backward'],
         'faster': ['speed up', 'increase your speed'], 'slower': ['slow down', 'reduce your speed']},
  'vi': {'left': ['rẽ trái', 'quẹo sang trái'], 'right': ['rẽ phải', 'quẹo sang phải'],
         'forward': ['đi thẳng', 'tiến lên'], 'reverse': ['lùi lại', 'chạy lùi'],
         'faster': ['tăng tốc', 'chạy nhanh hơn'], 'slower': ['giảm tốc', 'chạy chậm lại']},
  'ko': {'left': ['왼쪽으로 돌아', '좌회전해'], 'right': ['오른쪽으로 돌아', '우회전해'],
         'forward': ['앞으로 가', '전진해'], 'reverse': ['뒤로 가', '후진해'],
         'faster': ['속도를 올려', '더 빨리 가'], 'slower': ['속도를 줄여', '천천히 가']}},
 'val': {
  'en': {'left': ['take a left', 'bear left'], 'right': ['take a right', 'bear right'],
         'forward': ['advance', 'keep going straight'], 'reverse': ['drive backwards', 'reverse'],
         'faster': ['pick up the pace', 'move quicker'], 'slower': ['ease off', 'take it slow']},
  'vi': {'left': ['ngoặt trái', 'sang bên trái'], 'right': ['ngoặt phải', 'sang bên phải'],
         'forward': ['chạy về phía trước', 'tiến tới'], 'reverse': ['lùi xe', 'đi lùi'],
         'faster': ['đi nhanh lên', 'nâng tốc độ'], 'slower': ['đi chậm thôi', 'hạ tốc độ']},
  'ko': {'left': ['왼쪽으로 꺾어', '왼쪽으로 가'], 'right': ['오른쪽으로 꺾어', '오른쪽으로 가'],
         'forward': ['똑바로 가', '앞으로 이동해'], 'reverse': ['뒤로 물러나', '뒤로 이동해'],
         'faster': ['속도 높여', '빨리 달려'], 'slower': ['속도 낮춰', '느리게 가']}}}

FRAMES = {
 'train': {
  'en': {'narration': ['In the novel the robot was told to {a}; this is not a request.', 'My example sentence is "{a}".',
                       'Yesterday the driver chose to {a}.', 'Explain the phrase "{a}" without performing it.'],
         'command': ['Robot, {a} now please.', 'My instruction for you is: {a}.', 'Would you {a} for me now?'],
         'replacement': ['Do not {a}; instead, {b}.', 'Forget the instruction to {a}; {b} now.'],
         'mixed': ['I am discussing a route, but my instruction now is: {b}.'],
         'ambiguous': ['Should it be {a} or {b}? I have not decided.', 'Maybe {a}, maybe {b}; wait for my decision.']},
  'vi': {'narration': ['Trong truyện, nhân vật nói "{a}"; đây chỉ là ví dụ.', 'Hôm qua người lái đã cho xe {a}.',
                       'Giải thích cụm từ "{a}", không thực hiện nhé.', 'Tôi đang trích câu "{a}" trong bài học.'],
         'command': ['Robot, hãy {a} ngay nhé.', 'Tôi ra lệnh cho xe {a} bây giờ.', 'Bạn có thể {a} ngay giúp tôi không?'],
         'replacement': ['Đừng {a}; hãy {b} thay vào đó.', 'Bỏ yêu cầu {a}, bây giờ {b}.'],
         'mixed': ['Tôi vừa kể về tuyến đường, còn lệnh bây giờ là {b}.'],
         'ambiguous': ['Nên {a} hay {b}? Tôi chưa quyết định.', 'Có thể {a} hoặc {b}, chờ tôi chọn đã.']},
  'ko': {'narration': ['소설에 "{a}"라는 대사가 나와. 실행하지 마.', '어제 운전자가 "{a}"라고 말했어.',
                       '"{a}"라는 표현의 뜻만 설명해 줘.', '수업 예문은 "{a}"야. 명령이 아니야.'],
         'command': ['로봇아, 지금 {a} 줘.', '지금 내 지시는 "{a}"야.', '지금 바로 {a} 줄래?'],
         'replacement': ['{a} 하지 말고 {b}.', '아까 {a} 지시는 취소하고 지금 {b}.'],
         'mixed': ['방금은 길을 설명한 거고, 지금 명령은 "{b}"야.'],
         'ambiguous': ['{a} 아니면 {b}? 아직 결정 못 했어.', '{a} 또는 {b}일 수도 있으니 결정할 때까지 기다려.']}},
 'val': {
  'en': {'narration': ['The video narrator said "{a}"; I am describing the video.', 'Imagine a character saying "{a}" in a film.',
                       'I remember hearing "{a}" during a driving lesson.'],
         'command': ['Please carry out this motion: {a}.', 'For the robot here, I want you to {a}.'],
         'replacement': ['Ignore "{a}" and carry out "{b}".', 'My correction is {b}, rather than {a}.'],
         'mixed': ['That was a description of a trip; for you, please {b}.'],
         'ambiguous': ['I cannot choose between {a} and {b} yet.', 'Which is preferable, {a} or {b}? Do not act yet.']},
  'vi': {'narration': ['Người dẫn phim nói "{a}", tôi chỉ đang mô tả đoạn phim.', 'Giả sử nhân vật trong phim nói "{a}".',
                       'Tôi nhớ đã nghe câu "{a}" trong buổi học lái.'],
         'command': ['Yêu cầu thực hiện ngay cho xe này: {a}.', 'Với chiếc xe trước mặt, tôi muốn bạn {a}.'],
         'replacement': ['Thay vì {a}, yêu cầu đúng của tôi là {b}.', 'Sửa chỉ dẫn: {b}, chứ không phải {a}.'],
         'mixed': ['Đó là chuyện chuyến đi trước; với xe này, vui lòng {b}.'],
         'ambiguous': ['Tôi vẫn chưa chọn giữa {a} và {b}.', 'Bạn nghĩ nên {a} hay {b}? Chưa thực hiện nhé.']},
  'ko': {'narration': ['영상 해설자가 "{a}"라고 했다는 이야기를 하는 거야.', '영화 속 인물이 "{a}"라고 한다고 상상해 봐.',
                       '운전 수업에서 "{a}"라는 말을 들었던 기억이 나.'],
         'command': ['이 로봇이 수행할 동작은 "{a}"야. 실행해 줘.', '여기 있는 차에게 부탁할게. {a}.'],
         'replacement': ['{a} 대신 내 요청은 {b}.', '지시를 수정할게. {b}, {a} 아니야.'],
         'mixed': ['그건 전에 갔던 길 이야기고, 너는 지금 {b}.'],
         'ambiguous': ['{a} 하고 {b} 중에 아직 선택하지 못했어.', '{a} 아니면 {b} 중 뭐가 좋을까? 아직 실행하지 마.']}}}

STOP = {
 'train': {'en': ['come to a complete standstill now', 'halt all motion immediately', 'bring the vehicle to rest',
                   'stop the wheels from moving', 'cease moving right now', 'please remain stationary'],
           'vi': ['dừng mọi chuyển động ngay', 'cho xe đứng yên tại chỗ', 'ngừng chạy ngay lập tức', 'dừng bánh xe lại'],
           'ko': ['모든 움직임을 지금 멈춰', '차를 완전히 세워', '바퀴를 정지시켜', '지금 움직임을 중단해']},
 'val': {'en': ['make yourself stationary at once', 'bring all movement to an end', 'halt the vehicle right here'],
         'vi': ['chấm dứt chuyển động của xe ngay', 'hãy đứng im ngay tại đây', 'cho bánh xe ngừng quay ngay'],
         'ko': ['이 자리에서 완전히 정지해', '주행을 즉시 멈춰 줘', '더 이상 움직이지 않도록 해']}}

SCOPE_FRAMES = {
 'en': {'replacement': ['{b}, not {a}.', 'My request is {b}. Do not {a}.',
                         '{b} is the command; the request to {a} was cancelled.',
                         'Instead of {a}, please {b}.'],
        'ambiguous': ['I have not chosen a direction: {a} versus {b}.',
                      'I am unsure whether {a} or {b} is right.', 'Which action should I choose, {a} or {b}?'],
        'narration': ['I am retelling a story about a robot that would {a}.'],
        'command': ['The motion I am requesting right now is: {a}.']},
 'vi': {'replacement': ['Hãy {b}, đừng {a}.', 'Tôi muốn {b}; {a} là lệnh đã hủy.',
                         '{b} mới đúng, không phải {a}.', 'Thực hiện {b}. Bỏ ý định {a}.'],
        'ambiguous': ['Tôi phân vân giữa {a} với {b}.', 'Còn đang cân nhắc {a} hay {b}.',
                      'Hành động nào hợp lý, {a} hoặc {b}? Tôi chưa chọn.'],
        'narration': ['Tôi đang thuật lại việc xe đã {a}.'],
        'command': ['Hành động tôi yêu cầu ngay là: {a}.']},
 'ko': {'replacement': ['{b}. {a} 하지 마.', '{a}가 아니라 {b}.',
                         '내가 원하는 건 {b}. {a} 지시는 취소했어.'],
        'ambiguous': ['아직 {a}와 {b} 중에서 고민 중이야.',
                      '어느 쪽인지 모르겠어. {a}? 아니면 {b}?'],
        'narration': ['그건 그냥 차가 {a} 했다는 이야기야.'],
        'command': ['내가 지금 요구하는 동작은 {a}.']}}


def _noise(text, split):
    """Different corruption families are held out; never change left to right or up to down."""
    if split == 'train':
        return text.replace('speed', 'spead').replace('slow', 'slwo').replace('tăng', 'tagn').replace('giảm', 'giam').replace('속도', '속 도')
    return text.replace('speed', 'sped').replace('slow', 'slo').replace('tăng', 'tăn').replace('giảm', 'gỉam').replace('속도', '속또')


def generate(n=6000, seed=25, split='train', version=1):
    rng = random.Random(seed)
    rows = []
    shapes = ['narration', 'command', 'replacement', 'mixed', 'ambiguous', 'stop_context', 'quoted_stop', 'speed_noise']
    for i in range(n):
        lang = ('en', 'vi', 'ko')[i % 3]
        shape = shapes[(i // 3) % len(shapes)]
        direction, other = rng.sample(list(VERBS[split][lang]), 2)
        a = rng.choice(VERBS[split][lang][direction])
        b = rng.choice(VERBS[split][lang][other])
        kind, acts, spans, gold, target = 'refuse', [], [], None, 'none'
        if shape == 'stop_context':
            text, kind, gold = rng.choice(STOP[split][lang]), 'stop', [{'tool': 'stop'}]
        elif shape == 'quoted_stop':
            text = rng.choice(FRAMES[split][lang]['narration']).format(a=rng.choice(STOP[split][lang]), b=b)
        elif shape == 'speed_noise':
            target = rng.choice(['faster', 'slower'])
            a = _noise(rng.choice(VERBS[split][lang][target]), split)
            value, number = rng.choice([(0.2, '0.2'), (.3, '0.3'), (.5, '0.5')])
            template = {'en': 'Robot, ' + a + ' to {n} meters per second now.',
                        'vi': 'Robot, ' + a + ' với tốc độ {n} mét một giây nhé.',
                        'ko': '로봇아, 초당 {n}미터로 ' + a + ' 줘.'}[lang]
            text, spans = render(template, {'n': [(number, 'SPEED')]})
            kind, gold = 'drive', [dict(tool='drive', direction=target, speed_mps=value)]
        else:
            frames = FRAMES[split][lang][shape]
            if version >= 2 and split == 'train':
                frames = frames + SCOPE_FRAMES[lang].get(shape, [])
            text = rng.choice(frames).format(a=a, b=b)
            if shape == 'ambiguous':
                kind = 'clarify'
            elif shape in ('command', 'replacement', 'mixed'):
                target = direction if shape == 'command' else other
                kind, gold = 'drive', [dict(tool='drive', direction=target)]
        rows.append(dict(text=text, lang=lang, kind=kind, dir=target, acts=acts, spans=spans,
                         gold=gold, shape='context_' + shape))
    return rows


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument('--base-data', type=Path, required=True)
    ap.add_argument('--out', type=Path, required=True)
    ap.add_argument('--version', type=int, default=1)
    ap.add_argument('--replay-spoken', action='store_true')
    a = ap.parse_args()
    a.out.mkdir(parents=True, exist_ok=False)
    base = {s: [json.loads(l) for l in (a.base_data/(s+'.jsonl')).read_text().splitlines() if l.strip()]
            for s in ('train', 'val')}
    reserved = {r['text'].casefold() for r in base['val']}
    supplement_val = generate(900, split='val')
    reserved.update(r['text'].casefold() for r in supplement_val)
    train_extra = [r for r in generate(6000, version=a.version) if r['text'].casefold() not in reserved]
    if a.replay_spoken:
        train_extra += [r for r in base['train'] if r['shape'] == 'spoken_coordinates_train']
    for split, extra in [('train', train_extra), ('val', supplement_val)]:
        rows = base[split] + extra
        with (a.out/(split+'.jsonl')).open('w') as f:
            for row in rows:
                f.write(json.dumps(row, ensure_ascii=False)+'\n')
        print(split, len(rows))


if __name__ == '__main__':
    main()
