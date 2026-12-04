from ..registry import PROPOSE, READ, STOP, GROUND, ToolError, Tool  # noqa: F401
from ..geo import area_m2, bbox, centroid


def run(st, args):
    if len(st.area) < 3:
        raise ToolError('no_area', 'no area drawn')
    return dict(points=st.area, area_m2=round(area_m2(st.area), 1), center=list(centroid(st.area)), bbox=list(bbox(st.area)))


TOOL = Tool('get_area', 'The drawn area: size and center.', {'type': 'object'}, READ, run, phrases=dict(
    vi=['khu vực đã vẽ rộng bao nhiêu', 'cho xem {AREA}'], en=['how big is {AREA}', 'show {AREA}'],
    ko=['{AREA} 크기가 얼마야', '{AREA} 보여줘']))
