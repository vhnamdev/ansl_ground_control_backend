from ..registry import PROPOSE, READ, STOP, GROUND, ToolError, Tool  # noqa: F401


def run(st, args):
    return dict(detections=[dict(d) for d in st.detections])


TOOL = Tool('list_detections', 'Detections with position and confidence.', {'type': 'object'}, READ, run, phrases=dict(
    vi=['liệt kê các phát hiện', 'danh sách phát hiện', 'có phát hiện nào chưa'],
    en=['list the detections', 'show detections', 'any detections yet'],
    ko=['탐지 목록', '탐지된 것 보여줘', '발견한 것 있어']))
