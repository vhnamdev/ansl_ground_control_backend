"""Export a trained CommandNet to an OpenVINO model directory read by ugv_coordinator.cmd_model.CommandModel:
model.xml / .bin, tokenizer.json, labels.json, thresholds.json (when given)."""
import json
from pathlib import Path

import torch

from .generate import ACTS
from .net import KINDS, MAX_LEN, TAGS, CommandNet, tiny_encoder, tokenizer


class _Plain(torch.nn.Module):
    def __init__(self, net):
        super().__init__()
        self.net = net

    def forward(self, input_ids, attention_mask):
        return self.net(input_ids, attention_mask)


def export(net, tok, out, thresholds=None, compress=True):
    import openvino as ov
    out = Path(out)
    out.mkdir(parents=True, exist_ok=True)
    net = net.eval().cpu()
    ex = tok(['find the red car'], return_tensors='pt')
    with torch.no_grad():
        m = ov.convert_model(_Plain(net), example_input=(ex['input_ids'], ex['attention_mask']),
                             input=[('input_ids', [1, -1], ov.Type.i64), ('attention_mask', [1, -1], ov.Type.i64)])
    ov.save_model(m, str(out / 'model.xml'), compress_to_fp16=compress)
    tok.save_pretrained(str(out))
    (out / 'labels.json').write_text(json.dumps(dict(kinds=KINDS, acts=ACTS, tags=TAGS, max_len=MAX_LEN)))
    if thresholds:
        (out / 'thresholds.json').write_text(json.dumps(thresholds))
    return out


def build_tiny(out):
    """A random-init tiny model exported at full precision (tests); returns the torch net."""
    torch.manual_seed(0)
    net = CommandNet(tiny_encoder())
    export(net, tokenizer(), out, compress=False)
    return net
