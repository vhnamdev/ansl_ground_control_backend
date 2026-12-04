"""Export the local scope delta to FP32 OpenVINO for the NUC without a torch dependency."""
import hashlib,json
from pathlib import Path
import openvino as ov
import torch
from eval.nlu.scope_finetune import Model,ROOT,LABELS,tokenizer

class Plain(torch.nn.Module):
    def __init__(self,net):
        super().__init__();self.net=net
    def forward(self,input_ids,attention_mask):
        return self.net(input_ids,attention_mask)

def main():
    out=Path('runs_nlu/scope_partial_20261124')
    out.mkdir(exist_ok=True)
    assert not (out/'model.xml').exists(), 'do not overwrite an exported model'
    torch.set_num_threads(2)
    model=Model().eval()
    delta=torch.load(ROOT/'delta.pt',weights_only=True)
    status=model.load_state_dict(delta['state'],strict=False)
    assert not status.unexpected_keys
    assert all(k.startswith('encoder.') and not k.startswith(('encoder.encoder.layer.10.','encoder.encoder.layer.11.')) for k in status.missing_keys)
    model.encoder.set_attn_implementation('eager')
    tok=tokenizer();example=tok('Go forward instead of turning left.',return_tensors='pt')
    with torch.no_grad():
        converted=ov.convert_model(Plain(model),example_input=(example['input_ids'],example['attention_mask']),
            input=[('input_ids',[1,-1],ov.Type.i64),('attention_mask',[1,-1],ov.Type.i64)])
    ov.save_model(converted,str(out/'model.xml'),compress_to_fp16=False)
    tok.save_pretrained(out)
    (out/'scope.json').write_text(json.dumps(dict(labels=LABELS,high=.8,low=.3,max_tokens=128,
        delta_sha256=hashlib.sha256((ROOT/'delta.pt').read_bytes()).hexdigest(),confirmation_seconds=30),indent=2)+'\n')
    print(str(out),flush=True)
if __name__=='__main__':main()
