"""Export a trained TeamNet to the OpenVINO directory read by orgcs_coordinator.team.nlu_model.TeamNlu."""
import json
from pathlib import Path

import torch

from .labels import ACTS, KINDS, MAX_LEN, TAGS


class _Plain(torch.nn.Module):
    def __init__(self, net):
        super().__init__()
        self.net = net

    def forward(self, input_ids, attention_mask):
        return self.net(input_ids, attention_mask)


def export(net, tok, out, compress=True):
    import openvino as ov
    out = Path(out).expanduser()
    out.mkdir(parents=True, exist_ok=True)
    net = net.eval().cpu()
    ex = tok(['drone quét khu này'], return_tensors='pt')
    with torch.no_grad():
        m = ov.convert_model(_Plain(net), example_input=(ex['input_ids'], ex['attention_mask']),
                             input=[('input_ids', [1, -1], ov.Type.i64), ('attention_mask', [1, -1], ov.Type.i64)])
    ov.save_model(m, str(out / 'model.xml'), compress_to_fp16=compress)
    tok.save_pretrained(str(out))
    (out / 'labels.json').write_text(json.dumps(dict(kinds=KINDS, acts=ACTS, tags=TAGS, max_len=MAX_LEN)))
    return out
