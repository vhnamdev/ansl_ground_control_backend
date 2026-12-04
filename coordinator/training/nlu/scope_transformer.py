"""Offline multilingual transformer token-scope candidate; no ROS or motion output."""
import json, random, time
from pathlib import Path
import torch
from torch import nn
from eval.command_model.net import base_encoder, tokenizer
from eval.nlu.scope_span_experiment import dataset, TRAIN, TEST
from eval.nlu.scope_rules import extract
from ugv_coordinator.nlu import NluModel

LABELS=('other','selected','negated','quoted')
ROOT=Path('docs/validation/2026-11-24-nlu-scope/evidence/transformer_trial')
class Scope(nn.Module):
    def __init__(self):
        super().__init__();self.encoder=base_encoder();self.head=nn.Linear(self.encoder.config.hidden_size,len(LABELS))
        self.encoder.requires_grad_(False)
    def forward(self,ids,mask):
        with torch.no_grad():h=self.encoder(input_ids=ids,attention_mask=mask).last_hidden_state
        return self.head(h)


def encode(tok,rows):
    e=tok([r['text'] for r in rows],padding=True,truncation=True,max_length=128,return_offsets_mapping=True,return_tensors='pt')
    tags=torch.full(e['input_ids'].shape,-100,dtype=torch.long)
    for i,r in enumerate(rows):
        for j,(s,e_) in enumerate(e['offset_mapping'][i].tolist()):
            if s==e_:continue
            tags[i,j]=next((LABELS.index(a['role']) for a in r['spans'] if s<a['end'] and e_>a['start']),0)
    return e['input_ids'],e['attention_mask'],tags


def spans(model,tok,text,dev):
    enc=tok(text,return_offsets_mapping=True,return_tensors='pt');offs=enc.pop('offset_mapping')[0].tolist()
    with torch.no_grad(): probs=model(enc['input_ids'].to(dev),enc['attention_mask'].to(dev)).softmax(-1)[0].cpu()
    output=[]
    for (a,b),pr in zip(offs,probs):
        if a==b:continue
        idx=int(pr.argmax());role=LABELS[idx]
        if role=='other':continue
        if output and output[-1]['role']==role and not text[output[-1]['end']:a].strip():output[-1]['end']=b;output[-1]['confidence']=min(output[-1]['confidence'],float(pr[idx]))
        else:output.append(dict(start=a,end=b,role=role,confidence=float(pr[idx])))
    for x in output:x['text']=text[x['start']:x['end']]
    return output


def main():
    ROOT.mkdir(parents=True,exist_ok=True);random.seed(31);torch.manual_seed(31);torch.set_num_threads(2)
    previous={json.loads(l)['text'].casefold() for s in ('train','val') for l in Path('runs_nlu/data_context_scope_20261124/'+s+'.jsonl').read_text().splitlines()}
    train=dataset(TRAIN,previous);test=dataset(TEST,previous|{r['text'].casefold() for r in train})
    dev='cuda' if torch.cuda.is_available() else 'cpu'
    if dev=='cuda':torch.cuda.set_per_process_memory_fraction(.20)
    tok=tokenizer();model=Scope().to(dev);opt=torch.optim.AdamW(model.head.parameters(),lr=.001)
    weights=torch.tensor([.25,1.,1.,1.],device=dev)
    for epoch in range(15):
        random.shuffle(train);model.train();losses=[]
        for i in range(0,len(train),16):
            ids,mask,tags=encode(tok,train[i:i+16]);ids,mask,tags=ids.to(dev),mask.to(dev),tags.to(dev)
            pred=model(ids,mask);loss=nn.functional.cross_entropy(pred.reshape(-1,4),tags.reshape(-1),weight=weights,ignore_index=-100)
            opt.zero_grad();loss.backward();opt.step();losses.append(float(loss.detach()))
        print(json.dumps({'epoch':epoch+1,'loss':sum(losses)/len(losses)}),flush=True)
    torch.save({'head':model.head.state_dict(),'labels':LABELS,'base':'microsoft/Multilingual-MiniLM-L12-H384','encoder_frozen':True},ROOT/'head.pt')
    model.eval();nlu=NluModel('runs_nlu/model_context_scope_20261124');rows=[]
    for r in test:
        t=time.perf_counter();sp=spans(model,tok,r['text'],dev);elapsed=(time.perf_counter()-t)*1000
        sel=[s for s in sp if s['role']=='selected'];neg=[s for s in sp if s['role']=='negated'];quoted=[s for s in sp if s['role']=='quoted'];call=None
        if len(sel)==1 and not quoted:
            _,(o,v)=nlu.interpret(sel[0]['text'],r['lang'])
            if o=='call' and v.get('tool')=='drive':call=v
        rule=extract(r['text'],r['lang']);combo=call if rule and len(neg)==1 and len(sel)==1 and rule==(sel[0]['text'].casefold(),neg[0]['text'].casefold()) else None
        def score(x):return 'clarify' if x is None else 'correct' if r['gold'] and x.get('direction')==r['gold'] else 'wrong'
        gold={(s['start'],s['end'],s['role']) for s in r['spans']};pred={(s['start'],s['end'],s['role']) for s in sp}
        rows.append(dict(**r,predicted_spans=sp,span_exact=gold==pred,tagger=score(call),combined=score(combo),tag_ms=elapsed))
    from collections import Counter
    result=dict(train=len(train),test=len(test),span_exact=sum(r['span_exact'] for r in rows),tagger=dict(Counter(r['tagger'] for r in rows)),combined=dict(Counter(r['combined'] for r in rows)),rows=rows,device=dev,encoder_frozen=True)
    (ROOT/'results.json').write_text(json.dumps(result,ensure_ascii=False,indent=2)+'\n');print(json.dumps({k:v for k,v in result.items() if k!='rows'}),flush=True)
if __name__=='__main__':main()
