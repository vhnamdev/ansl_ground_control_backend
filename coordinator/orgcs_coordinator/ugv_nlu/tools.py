# Vendored from multi_agent_ugv/ugv_ws/src/ugv_coordinator/ugv_coordinator/tools.py, copied 2026-11-30.
# Modifications: none to logic; only the package name in the (relative) imports is unchanged. No ROS dependency.
"""Tool-call validation: the LLM proposes, this decides. Normalises labels / colours, checks types and the operating
area, and returns (True, task) or (False, reason)."""
LABELS = {'car': 'car', 'vehicle': 'car', 'truck': 'truck', 'pickup': 'truck', 'bus': 'bus', 'person': 'person',
          'people': 'person', 'man': 'person', 'woman': 'person', 'pedestrian': 'person', 'bicycle': 'bicycle',
          'bike': 'bicycle', 'motorcycle': 'motorcycle', 'motorbike': 'motorcycle', '': '',
          # Vietnamese, in case the LLM copies the operator's word into the JSON
          'xe': 'car', 'ô tô': 'car', 'oto': 'car', 'xe ô tô': 'car', 'xe con': 'car', 'xe tải': 'truck',
          'xe bán tải': 'truck', 'xe buýt': 'bus', 'người': 'person', 'người đi bộ': 'person', 'xe đạp': 'bicycle',
          'xe máy': 'motorcycle',
          # Korean
          '자동차': 'car', '차': 'car', '승용차': 'car', '트럭': 'truck', '화물차': 'truck', '버스': 'bus', '사람': 'person',
          '보행자': 'person', '자전거': 'bicycle', '오토바이': 'motorcycle'}
COLOURS = {'red', 'orange', 'yellow', 'green', 'blue', 'purple', 'brown', 'white', 'gray', 'black', ''}
COLOUR_ALIAS = {'any': '', 'none': '', 'all': '', 'any colour': '', 'any color': '', 'grey': 'gray', 'silver': 'gray', 'đỏ': 'red', 'cam': 'orange', 'vàng': 'yellow', 'xanh lá': 'green',
                'xanh lá cây': 'green', 'xanh dương': 'blue', 'xanh': 'blue', 'tím': 'purple', 'nâu': 'brown',
                'trắng': 'white', 'xám': 'gray', 'bạc': 'gray', 'đen': 'black',
                '빨간': 'red', '빨간색': 'red', '빨강': 'red', '주황': 'orange', '주황색': 'orange', '노란': 'yellow',
                '노란색': 'yellow', '노랑': 'yellow', '초록': 'green', '초록색': 'green', '녹색': 'green', '파란': 'blue',
                '파란색': 'blue', '파랑': 'blue', '보라': 'purple', '보라색': 'purple', '갈색': 'brown', '흰': 'white',
                '흰색': 'white', '하얀': 'white', '하얀색': 'white', '회색': 'gray', '은색': 'gray', '검은': 'black',
                '검은색': 'black', '검정': 'black', '까만': 'black'}
REASONS_VI = {'label': 'mình chỉ nhận ra được ô tô, xe tải, xe buýt, người, xe đạp và xe máy',
              'colour': 'mình không biết màu "{}"', 'find': 'lệnh tìm cần loại vật hoặc màu',
              'xy': 'lệnh đi tới cần toạ độ x và y', 'area': 'điểm ({:.0f}, {:.0f}) nằm ngoài khu vực hoạt động',
              'id': 'cần số hiệu của vật', 'ids': 'cần số hiệu của hai vật', 'tool': 'mình không có lệnh "{}"',
              'obj': 'lệnh không hợp lệ', 'dup': 'hai việc trùng mã "{}"',
              'ref': 'việc "{}" nhắc tới việc không có là "{}"', 'cycle': 'các việc chờ nhau thành vòng tròn',
              'finds': 'mình chỉ tìm được tối đa {} thứ cùng lúc', 'cancel': 'không có việc "{}"'}
REASONS_KO = {'label': '저는 자동차, 트럭, 버스, 사람, 자전거, 오토바이만 알아볼 수 있어요',
              'colour': '"{}" 색은 몰라요', 'find': '찾으려면 물체 종류나 색이 필요해요',
              'xy': '이동하려면 x, y 좌표가 필요해요', 'area': '({:.0f}, {:.0f}) 지점은 작업 구역 밖이에요',
              'id': '물체 번호가 필요해요', 'ids': '물체 번호 두 개가 필요해요', 'tool': '"{}" 명령은 없어요',
              'obj': '잘못된 명령이에요', 'dup': '작업 번호 "{}"가 겹쳐요',
              'ref': '"{}" 작업이 없는 작업 "{}"을 가리켜요', 'cycle': '작업들이 서로를 기다리고 있어요',
              'finds': '한 번에 최대 {}개까지만 찾을 수 있어요', 'cancel': '"{}" 작업은 없어요'}
REASONS = {'vi': REASONS_VI, 'ko': REASONS_KO}
AREA = 60.                         # m: goals farther than this from the map origin are refused


def _num(v):
    try:
        return float(v)
    except (TypeError, ValueError):
        return None


def validate(call, find_time=600., explore_time=600., lang='en'):
    """Returns (True, task) or (False, reason); the reason is in `lang` ('en', 'vi' or 'ko')."""
    ok, out = _validate(call, find_time, explore_time)
    if ok or lang not in REASONS:
        return ok, out if ok else out[1]
    key, args = out[0], out[2:]
    return False, REASONS[lang][key].format(*args)


def _validate(call, find_time, explore_time):
    if not isinstance(call, dict):
        return False, ('obj', 'tool call is not an object')
    tool = str(call.get('tool', '')).lower()
    if tool == 'velocity':
        import math
        v = _num(call.get('linear_mps'))
        w = _num(call.get('angular_rps'))
        duration = _num(call.get('duration_s'))

        values = (v, w, duration)
        if any(x is None or not math.isfinite(x) for x in values):
            return False, ('obj', 'motion requires finite numeric parameters')

        # Mission V2 currently supports nonnegative forward velocity.
        if not (0.0 <= v <= 0.20):
            return False, ('obj', 'linear velocity outside limits')
        if not (-0.50 <= w <= 0.50):
            return False, ('obj', 'angular velocity outside limits')
        if not (0.2 <= duration <= 2.0):
            return False, ('obj', 'duration outside limits')

        if v == 0.0 and w == 0.0:
            return True, {'tool': 'stop'}

        return True, {
            'tool': 'velocity',
            'linear_mps': v,
            'angular_rps': w,
            'duration_s': duration
        }

    if tool == 'stop':
        return True, {'tool': 'stop'}
    if tool in ('list', 'status'):
        return True, {'tool': tool}
    if tool == 'explore':
        t = _num(call.get('time_limit', explore_time))
        return True, {'tool': 'explore', 'time_limit': t if t and t > 0 else explore_time}
    if tool == 'find':
        label = str(call.get('label', '') or '').lower().strip()
        color = str(call.get('color', '') or '').lower().strip()
        color = COLOUR_ALIAS.get(color, color)
        if label not in LABELS:
            return False, ('label', f'I cannot detect "{label}"; I know cars, trucks, buses, people, bicycles and motorcycles')
        if color not in COLOURS:
            return False, ('colour', f'unknown colour "{color}"', color)
        if not LABELS[label] and not color:
            return False, ('find', 'find needs an object type or a colour')
        t = _num(call.get('time_limit', find_time))
        return True, {'tool': 'find', 'label': LABELS[label], 'color': color, 'time_limit': t if t and t > 0 else find_time}
    if tool == 'go_to':
        x, y = _num(call.get('x')), _num(call.get('y'))
        if x is None or y is None:
            return False, ('xy', 'go_to needs numeric x and y')
        if abs(x) > AREA or abs(y) > AREA:
            return False, ('area', f'({x:.0f}, {y:.0f}) is outside the operating area', x, y)
        return True, {'tool': 'go_to', 'x': x, 'y': y}
    if tool == 'go_to_object':
        # 'object' (plans: 'id' is the task's own id); 'id' is still accepted for a single tool call
        i = _num(call.get('object', call.get('id')))
        return (True, {'tool': 'go_to_object', 'object': int(i)}) if i is not None else \
            (False, ('id', 'go_to_object needs an object id'))
    if tool == 'distance':
        a, b = _num(call.get('a')), _num(call.get('b'))
        return (True, {'tool': 'distance', 'a': int(a), 'b': int(b)}) if a is not None and b is not None else \
            (False, ('ids', 'distance needs two object ids'))
    return False, ('tool', f'unknown tool "{tool}"', tool)
