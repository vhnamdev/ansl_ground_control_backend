"""Development-only multilingual spoken-coordinate data, with held-out wording and integer magnitudes.

This supplements the frozen v2 training files; it never opens a sealed evaluation set.
"""
import argparse
import json
import random
from pathlib import Path
from eval.nlu.generate import render

EN_UNITS = 'zero one two three four five six seven eight nine ten eleven twelve thirteen fourteen fifteen sixteen seventeen eighteen nineteen'.split()
EN_TENS = ['', '', 'twenty', 'thirty', 'forty', 'fifty', 'sixty', 'seventy', 'eighty', 'ninety']
VI_UNITS = 'không một hai ba bốn năm sáu bảy tám chín'.split()
KO_UNITS = list('영일이삼사오육칠팔구')
KO_NATIVE = '영 하나 둘 셋 넷 다섯 여섯 일곱 여덟 아홉 열'.split()
TEMPLATES = {
 'train': {
  'en': ['go to x equals {x}, y equals {y}', 'drive to x {x} and y {y}', 'move to ({x}, {y})',
         'go to coordinates {x} and {y}', 'go to y {y}, x {x}'],
  'vi': ['đi tới tọa độ x là {x}, y là {y}', 'di chuyển đến x bằng {x}, y bằng {y} nhé',
         'đi đến điểm ({x}, {y})', 'tới y {y}, x {x}'],
  'ko': ['x {x}, y {y} 좌표로 가', 'x는 {x}, y는 {y}인 곳으로 가', '좌표 ({x}, {y})로 이동해',
         'y {y}, x {x} 좌표로 가']},
 'val': {
  'en': ['please navigate to the point with x {x} and y {y}', 'the destination is x {x}, y {y}; head there'],
  'vi': ['hãy đưa xe đến vị trí có x {x} và y {y}', 'đích cần tới là x {x}, y {y}'],
  'ko': ['목표 위치는 x {x}, y {y}야. 그곳으로 이동해 줘', 'x 좌표 {x}, y 좌표 {y} 지점으로 가 주세요']}}


def integer_words(n, lang, native=False):
    if lang == 'en':
        return EN_UNITS[n] if n < 20 else EN_TENS[n // 10] + (' ' + EN_UNITS[n % 10] if n % 10 else '')
    if lang == 'vi':
        if n < 10:
            return VI_UNITS[n]
        if n < 20:
            return 'mười' + (' ' + ('lăm' if n == 15 else VI_UNITS[n % 10]) if n % 10 else '')
        return VI_UNITS[n // 10] + ' mươi' + (' ' + ('mốt' if n % 10 == 1 else 'lăm' if n % 10 == 5 else VI_UNITS[n % 10]) if n % 10 else '')
    if native and n <= 10:
        return KO_NATIVE[n]
    return KO_UNITS[n] if n < 10 else (KO_UNITS[n // 10] if n >= 20 else '') + '십' + (KO_UNITS[n % 10] if n % 10 else '')


def quantity(rng, lang, split):
    whole = rng.randint(0, 25) if split == 'train' else rng.randint(31, 49)
    fraction = rng.choice(('', '', '', '5', '25', '05'))
    negative = rng.random() < .4
    text = integer_words(whole, lang, native=rng.random() < .25)
    if fraction:
        marker = {'en': ' point ', 'vi': ' phẩy ', 'ko': ' 점 '}[lang]
        text += marker + ' '.join(integer_words(int(d), lang) for d in fraction)
    value = float(str(whole) + ('.' + fraction if fraction else ''))
    if negative:
        text = {'en': 'minus ', 'vi': 'âm ', 'ko': '마이너스 '}[lang] + text
        value = -value
    return value, text


def generate(n=3600, seed=24, split='train'):
    rng = random.Random(seed)
    rows = []
    for i in range(n):
        lang = ('en', 'vi', 'ko')[i % 3]
        x, xs = quantity(rng, lang, split)
        y, ys = quantity(rng, lang, split)
        text, spans = render(rng.choice(TEMPLATES[split][lang]), {'x': [(xs, 'X')], 'y': [(ys, 'Y')]})
        rows.append(dict(text=text, spans=spans, lang=lang, kind='plan', dir='none', acts=['go_to'],
                         shape='spoken_coordinates_' + split, gold=[dict(id='a', tool='go_to', x=x, y=y)]))
    return rows


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument('--base-data', type=Path, required=True)
    ap.add_argument('--out', type=Path, required=True)
    a = ap.parse_args()
    a.out.mkdir(parents=True, exist_ok=False)
    for split, count in [('train', 6000), ('val', 600)]:
        original = [json.loads(s) for s in (a.base_data / (split + '.jsonl')).read_text().splitlines() if s.strip()]
        rows = original + generate(count, split=split)
        with (a.out / (split + '.jsonl')).open('w') as f:
            for row in rows:
                f.write(json.dumps(row, ensure_ascii=False) + '\n')
        print(split, len(rows))


if __name__ == '__main__':
    main()
