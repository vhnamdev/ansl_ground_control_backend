# Vendored from multi_agent_ugv/ugv_ws/src/ugv_coordinator/ugv_coordinator/numbers.py, copied 2026-11-30.
# Modifications: none to logic; only the package name in the (relative) imports is unchanged. No ROS dependency.
"""Parse bounded spoken quantities consistently for slots and transcript grounding.

Supported: English, Vietnamese and Korean integers below 10,000, signed numbers,
spoken decimal digits, and digit notation. Unrecognised or partial spans return None.
"""
import math
import re
import unicodedata

EN_SMALL = dict(zip('zero one two three four five six seven eight nine ten eleven twelve thirteen fourteen fifteen sixteen seventeen eighteen nineteen'.split(), range(20)))
EN_TENS = dict(zip('twenty thirty forty fifty sixty seventy eighty ninety'.split(), range(20, 100, 10)))
VI_DIGITS = dict(zip('khong mot hai ba bon nam sau bay tam chin'.split(), range(10)))
VI_DIGITS.update(tu=4, lam=5)
VI_WORDS = set('không một hai ba bốn năm sáu bảy tám chín tư lăm mốt mười mươi trăm nghìn ngàn linh lẻ phẩy'.split())
KO_DIGITS = dict(zip('영 일 이 삼 사 오 육 칠 팔 구'.split(), range(10)), 공=0)
KO_NATIVE = dict(zip('하나 둘 셋 넷 다섯 여섯 일곱 여덟 아홉 열'.split(), range(1, 11)))
KO_NATIVE.update({'한': 1, '두': 2, '세': 3, '네': 4})
KO_NATIVE['스무'] = 20
KO_TENS = dict(zip('스물 서른 마흔 쉰 예순 일흔 여든 아흔'.split(), range(20, 100, 10)))
TOKEN = re.compile(r'\d+(?:[.,]\d+)?|[^\W\d_]+|[+−-]', re.UNICODE)


def _plain(text):
    return ''.join(c for c in unicodedata.normalize('NFD', text.casefold()) if not unicodedata.combining(c)).replace('đ', 'd')


def _en(words):
    if not words:
        return None
    if 'thousand' in words or 'hundred' in words:
        unit = 'thousand' if 'thousand' in words else 'hundred'
        if words.count(unit) != 1:
            return None
        at = words.index(unit)
        head = _en(words[:at])
        tail = words[at + 1:]
        if tail[:1] == ['and']:
            tail = tail[1:]
        rest = _en(tail) if tail else 0
        scale = 1000 if unit == 'thousand' else 100
        if head is None or not 1 <= head <= 9 or rest is None or not 0 <= rest < scale:
            return None
        return head * scale + rest
    if len(words) == 1:
        return EN_SMALL.get(words[0], EN_TENS.get(words[0]))
    if len(words) == 2 and words[0] in EN_TENS and words[1] in EN_SMALL and 0 < EN_SMALL[words[1]] < 10:
        return EN_TENS[words[0]] + EN_SMALL[words[1]]
    return None


def _vi(words):
    if not words:
        return None
    for names, scale in [(('nghin', 'ngan'), 1000), (('tram',), 100)]:
        indexes = [i for i, w in enumerate(words) if w in names]
        if indexes:
            if len(indexes) != 1:
                return None
            at = indexes[0]
            head = _vi(words[:at])
            tail = words[at + 1:]
            if tail[:1] in (['linh'], ['le']):
                tail = tail[1:]
            rest = _vi(tail) if tail else 0
            if head is None or not 0 <= head <= 9 or rest is None or not 0 <= rest < scale:
                return None
            return head * scale + rest
    if len(words) == 1:
        return 10 if words[0] == 'muoi' else VI_DIGITS.get(words[0])
    if words[0] == 'muoi' and len(words) == 2 and words[1] in VI_DIGITS:
        return 10 + VI_DIGITS[words[1]]
    if len(words) in (2, 3) and words[0] in VI_DIGITS and words[1] == 'muoi':
        if len(words) == 2:
            return 10 * VI_DIGITS[words[0]]
        if words[2] in VI_DIGITS:
            return 10 * VI_DIGITS[words[0]] + VI_DIGITS[words[2]]
    return None


def _ko(words):
    text = ''.join(words)
    if text in KO_NATIVE:
        return KO_NATIVE[text]
    for tens, value in KO_TENS.items():
        if text.startswith(tens):
            tail = text[len(tens):]
            return value if not tail else value + KO_NATIVE[tail] if tail in KO_NATIVE and KO_NATIVE[tail] < 10 else None
    if text.startswith('열') and text[1:] in KO_NATIVE and KO_NATIVE[text[1:]] < 10:
        return 10 + KO_NATIVE[text[1:]]
    if text in KO_DIGITS:
        return KO_DIGITS[text]
    total, digit, previous = 0, None, 10000
    for ch in text:
        if ch in KO_DIGITS:
            if digit is not None:
                return None
            digit = KO_DIGITS[ch]
        elif ch in '십백천':
            unit = {'십': 10, '백': 100, '천': 1000}[ch]
            if unit >= previous or digit == 0:
                return None
            total += (digit if digit is not None else 1) * unit
            previous, digit = unit, None
        else:
            return None
    return total + (digit or 0) if text else None


def parse_number(text, lang=None):
    """Parse an entire numeric span; never salvage the first digit from malformed text."""
    t = text.strip().casefold().replace('−', '-')
    sign = 1
    m = re.match(r'^(minus\b|negative\b|âm\b|am\b|마이너스|플러스|plus\b|dương\b|duong\b|[+-])\s*', t)
    if m:
        sign = -1 if m[1] in ('minus', 'negative', 'âm', 'am', '마이너스', '-') else 1
        t = t[m.end():]
    if not t or t[0] in '+-':
        return None
    if re.fullmatch(r'\d+(?:[.,]\d+)?', t):
        value = sign * float(t.replace(',', '.'))
        return value if math.isfinite(value) else None
    languages = (lang,) if lang in ('en', 'vi', 'ko') else ('en', 'vi', 'ko')
    for language in languages:
        value = re.sub(r'(?<=[a-z])-(?=[a-z])', ' ', t) if language == 'en' else t
        if language == 'vi':
            # Accent removal must not turn ordinary words such as bây/từ into bảy/tư.
            if any(_plain(w) != w and w not in VI_WORDS for w in value.split()):
                continue
            value = _plain(value)
        words = value.split()
        marker = {'en': 'point', 'vi': 'phay', 'ko': '점'}[language]
        if language == 'ko':
            value = ''.join(words)
            parts = value.split(marker)
            left = [parts[0]]
            right = list(parts[1]) if len(parts) == 2 else []
        else:
            parts = value.split(marker)
            left = parts[0].split()
            right = parts[1].split() if len(parts) == 2 else []
        if len(parts) > 2:
            continue
        parser = {'en': _en, 'vi': _vi, 'ko': _ko}[language]
        whole = int(parts[0]) if parts[0].strip().isdigit() else parser(left)
        if whole is None or not 0 <= whole < 10000:
            continue
        if len(parts) == 2:
            digits = []
            for w in right:
                v = int(w) if len(w) == 1 and w.isdigit() else parser([w])
                if v is None or not 0 <= v <= 9:
                    break
                digits.append(str(v))
            if not digits or len(digits) != len(right):
                continue
            return sign * float(f'{whole}.' + ''.join(digits))
        return sign * float(whole)
    return None


def mentions(text):
    """Extract numeric phrases with the same grammar used for complete slots.

    Commas without surrounding spaces inside digits are decimal separators. Ambiguous
    coordinate pairs should use a delimiter with spaces or explicit x/y labels.
    """
    # The one-second denominator is part of m/s, not a second independent quantity.
    text = re.sub(r'\b(mét|met)\s+(một|mot|1)\s+(giây|giay)\b', r'\1/\3', text.casefold())
    tokens = list(TOKEN.finditer(text.replace('−', '-')))
    values, i = [], 0
    while i < len(tokens):
        # Vietnamese không is usually negation; zero requires a numeric position, unit or compound.
        if tokens[i].group() in ('không', 'khong') and len(tokens) > 1:
            prev = tokens[i - 1].group() if i else ''
            nxt = tokens[i + 1].group() if i + 1 < len(tokens) else ''
            prefix = text[:tokens[i].start()]
            suffix = text[tokens[i].end():]
            numeric = (prev in ('x', 'y', 'âm', 'am', 'minus', 'negative', '-', '+')
                       or (prev in ('là', 'la', 'bằng', 'bang') and i > 1 and tokens[i - 2].group() in ('x', 'y'))
                       or nxt in ('phẩy', 'phay', 'trăm', 'tram', 'mét', 'met', 'giây', 'giay', 'm', 's')
                       or bool(re.search(r'[:,(]\s*$', prefix)))
            if not numeric:
                if nxt in ('và', 'va') and i + 2 < len(tokens):
                    numeric = parse_number(tokens[i + 2].group(), 'vi') is not None
                elif prev in ('và', 'va') and i > 1:
                    numeric = parse_number(tokens[i - 2].group(), 'vi') is not None
                elif suffix.lstrip().startswith(',') and i + 1 < len(tokens):
                    numeric = parse_number(nxt, 'vi') is not None
            if not numeric:
                i += 1
                continue
        # 이 before a noun means "this"; a coordinate slot or 이 미터 still means the number two.
        if tokens[i].group() == '이' and i + 1 < len(tokens) and re.fullmatch(
                r'(로봇|차|물체|방향|지점|명령|임무|사람|문장|이야기)(은|는|이|가|을|를|의)?', tokens[i + 1].group()):
            i += 1
            continue
        best = None
        for j in range(i + 1, min(len(tokens), i + 24) + 1):
            if any(text[tokens[k].end():tokens[k + 1].start()].strip() for k in range(i, j - 1)):
                break
            phrase = text[tokens[i].start():tokens[j - 1].end()]
            value = parse_number(phrase)
            if value is None:
                # Korean quantities may carry a postposition after the last numeric syllable.
                stem = re.sub(r'(으로|에서|까지|미터|번|초|로|은|는|을|를|에|인|야)$', '', phrase)
                if stem != phrase:
                    value = parse_number(stem, 'ko')
            if value is not None:
                best = (j, value)
        if best:
            i, value = best
            values.append(value)
        else:
            i += 1
    return values
