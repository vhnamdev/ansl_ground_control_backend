"""Partial encoder fine-tuning for action scope; synthetic frozen test, PC only."""
import copy, hashlib, json, random, time
from collections import Counter
from pathlib import Path
import torch
from torch import nn
from eval.command_model.net import base_encoder, tokenizer
import eval.nlu.scope_span_experiment as old
from eval.nlu.scope_rules import extract
from ugv_coordinator.nlu import NluModel

ROOT=Path('docs/validation/2026-11-24-nlu-scope/evidence/partial_finetune')
LABELS=('other','selected','negated','quoted','uncertain')
EXTRA={
'en':{'replace':['{b} is required, not {a}.','Please {b}; do not {a}.','Cancel {a} and do {b}.','My request is {b} rather than {a}.'],
      'quote':['I am describing a car that would {a}.','The sentence "{a}" is a quotation, not an instruction.'],
      'ambiguous':['I am undecided between {a} and {b}.','I am unsure whether to {a} or {b}.'],
      'command':['Robot, carry out {a}.','I want you to {a}.']},
'vi':{'replace':['Hãy {b}, không phải {a}.','Yêu cầu là {b}; đừng {a}.','Hủy {a} và thực hiện {b}.','Tôi muốn {b} thay vì {a}.'],
      'quote':['Tôi đang mô tả chiếc xe từng {a}.','Câu "{a}" chỉ là trích dẫn.'],
      'ambiguous':['Tôi phân vân giữa {a} và {b}.','Tôi chưa biết nên {a} hay {b}.'],
      'command':['Xe hãy thực hiện {a}.','Tôi muốn xe {a}.']},
'ko':{'replace':['{b}. {a} 하지 마.','내 요청은 {b}. {a} 아니야.','{a} 지시는 취소하고 {b}.'],
      'quote':['차가 {a}라고 했다는 이야기를 하는 거야.','문장 "{a}"는 인용일 뿐이야.'],
      'ambiguous':['{a}와 {b} 중 아직 선택하지 못했어.','{a} 또는 {b} 중에 고민 중이야.'],
      'command':['로봇아, 지금 {a}.','내 지시는 {a}.']}}
FRESH={
'en':{'replace':['Discard the idea of {a}; the requested action is {b}.','The action to perform is {b}, as opposed to {a}.'],
      'quote':['A character in a documentary mentioned {a}; I am only recounting it.'],
      'ambiguous':['I still cannot settle on either {a} or {b}.'],
      'command':['For this vehicle, execute {a} immediately.']},
'vi':{'replace':['Bác bỏ việc {a}; hành động cần làm là {b}.','Hành động cần thực hiện là {b}, chứ không phải {a}.'],
      'quote':['Nhân vật trong phim nhắc đến việc {a}; tôi chỉ thuật lại.'],
      'ambiguous':['Tôi vẫn chưa quyết được giữa {a} với {b}.'],
      'command':['Với xe này, thực hiện ngay việc {a}.']},
'ko':{'replace':['{a}는 제외하고 실제 요청은 {b}.','실행할 동작은 {b}. {a}는 제외해.'],
      'quote':['다큐멘터리 속 인물이 {a}라고 했다는 말을 전하는 거야.'],
      'ambiguous':['{a}와 {b} 중에서 아직 어느 쪽인지 정하지 못했어.'],
      'command':['이 차량에게 바로 {a} 지시해.']}}
STOPS={'en':['halt all motion','stop immediately','bring the vehicle to rest'],
       'vi':['dừng xe ngay','ngừng di chuyển','cho xe đứng yên'],
       'ko':['지금 멈춰','차를 세워','움직임을 중단해']}

def build():
    frames=copy.deepcopy(old.TRAIN)
    for lang in frames:
        for shape,items in EXTRA[lang].items():frames[lang][shape]+=items
    # Existing TEST is development only; new authored FRESH is frozen before fitting.
    tr=old.dataset(frames);dev=old.dataset(old.TEST);test=old.dataset(FRESH)
    for rows in (tr,dev,test):
        for r in rows:
            if r['shape']=='ambiguous':
                for s in r['spans']:s['role']='uncertain'
    # Add positive Stop and quoted Stop, retaining both behaviors in every split.
    for split,rows in enumerate((tr,dev,test)):
        for lang,phrases in STOPS.items():
            for phrase in phrases:
                text=([phrase,'Please '+phrase if lang=='en' else phrase+'!',phrase+'.'][split])
                rows.append(dict(text=text,lang=lang,shape='stop',gold='stop',spans=[dict(start=0,end=len(text.rstrip('.!')),role='selected',text=text.rstrip('.!'))]))
                frame={'en':'The quoted words are "{}".','vi':'Đây là câu trích dẫn "{}".','ko':'인용 문장은 "{}"야.'}[lang]
                text=frame.format(phrase);start=text.index(phrase)
                rows.append(dict(text=text,lang=lang,shape='quote_stop',gold=None,spans=[dict(start=start,end=start+len(phrase),role='quoted',text=phrase)]))
    # Deduplicate across splits without relabeling or replacing gold after scoring.
    seen=set();out=[]
    for rows in (tr,dev,test):
        kept=[]
        for r in rows:
            key=r['text'].casefold()
            if key not in seen:kept.append(r);seen.add(key)
        out.append(kept)
    return out

class Model(nn.Module):
    def __init__(self):
        super().__init__();self.encoder=base_encoder();self.encoder.requires_grad_(False)
        for layer in self.encoder.encoder.layer[-2:]:layer.requires_grad_(True)
        self.head=nn.Linear(self.encoder.config.hidden_size,len(LABELS))
    def forward(self,ids,mask):return self.head(self.encoder(input_ids=ids,attention_mask=mask).last_hidden_state)

def batch(tok,rows):
    e=tok([r['text'] for r in rows],padding=True,truncation=True,max_length=128,return_offsets_mapping=True,return_tensors='pt')
    tags=torch.full(e['input_ids'].shape,-100,dtype=torch.long)
    for i,r in enumerate(rows):
        for j,(a,b) in enumerate(e['offset_mapping'][i].tolist()):
            if a!=b:tags[i,j]=next((LABELS.index(s['role']) for s in r['spans'] if a<s['end'] and b>s['start']),0)
    return e['input_ids'],e['attention_mask'],tags

def predict(model,tok,r,dev):
    e=tok(r['text'],return_offsets_mapping=True,return_tensors='pt');offsets=e.pop('offset_mapping')[0].tolist()
    with torch.no_grad():pr=model(e['input_ids'].to(dev),e['attention_mask'].to(dev)).softmax(-1)[0].cpu()
    spans=[]
    for (a,b),p in zip(offsets,pr):
        if a==b:continue
        k=int(p.argmax());role=LABELS[k]
        if role=='other':continue
        if spans and spans[-1]['role']==role and not r['text'][spans[-1]['end']:a].strip():
            spans[-1]['end']=b;spans[-1]['confidence']=min(spans[-1]['confidence'],float(p[k]))
        else:spans.append(dict(start=a,end=b,role=role,confidence=float(p[k])))
    for s in spans:s['text']=r['text'][s['start']:s['end']]
    return spans

def agreement(call, spans, rule):
    """A recognized contrast must agree on both selected and rejected spans; otherwise clarify."""
    if rule is None:
        return call
    sel=[s for s in spans if s['role']=='selected']
    neg=[s for s in spans if s['role']=='negated']
    return call if len(sel)==len(neg)==1 and rule==(sel[0]['text'].casefold(),neg[0]['text'].casefold()) else None


def assess(rows,preds,nlu,threshold):
    output=[]
    for r,sp in zip(rows,preds):
        sel=[s for s in sp if s['role']=='selected'];blocked=any(s['role'] in ('quoted','uncertain') for s in sp);call=None
        if len(sel)==1 and not blocked and sel[0]['confidence']>=threshold:
            _,(o,c)=nlu.interpret(sel[0]['text'],r['lang'])
            if o=='call' and c.get('tool') in ('drive','stop'):call=c
        rule=extract(r['text'],r['lang']);combined=agreement(call,sp,rule)
        def score(c):
            if c is None:return 'clarify'
            action='stop' if c.get('tool')=='stop' else c.get('direction')
            return 'correct' if r['gold'] is not None and action==r['gold'] else 'wrong'
        _,(o,base)=nlu.interpret(r['text'],r['lang'])
        # Preserve the existing immediate Stop path; this scope filter must not suppress it.
        if o=='call' and base.get('tool')=='stop':combined=base
        rule_call=None
        if rule:
            _,(ro,rc)=nlu.interpret(rule[0],r['lang'])
            if ro=='call' and rc.get('tool') in ('drive','stop'):rule_call=rc
        exact={(s['start'],s['end'],s['role']) for s in sp}=={(s['start'],s['end'],s['role']) for s in r['spans']}
        output.append(dict(**r,predicted=sp,span_exact=exact,baseline=score(base if o=='call' else None),rules=score(rule_call),model=score(call),combined=score(combined)))
    return {'n':len(rows),'span_exact':sum(r['span_exact'] for r in output),'stats':{k:dict(Counter(r[k] for r in output)) for k in ('baseline','rules','model','combined')},'rows':output}

def main():
    ROOT.mkdir(parents=True,exist_ok=False);random.seed(41);torch.manual_seed(41);torch.set_num_threads(2)
    rows=build();manifest={}
    for name,part in zip(('train','dev','test'),rows):
        raw=''.join(json.dumps(r,ensure_ascii=False)+'\n' for r in part);(ROOT/(name+'.jsonl')).write_text(raw);manifest[name]={'n':len(part),'sha256':hashlib.sha256(raw.encode()).hexdigest()}
    manifest.update(note='authored synthetic frozen frames, not independent human/audio; old sealed sets unused',epochs=12,last_layers=2,seed=41)
    (ROOT/'freeze.json').write_text(json.dumps(manifest,indent=2)+'\n');print(json.dumps(manifest),flush=True)
    dev='cuda' if torch.cuda.is_available() else 'cpu'
    if dev=='cuda':torch.cuda.set_per_process_memory_fraction(.22)
    tok=tokenizer();model=Model().to(dev)
    opt=torch.optim.AdamW([{'params':[p for p in model.encoder.parameters() if p.requires_grad],'lr':2e-5},{'params':model.head.parameters(),'lr':.001}])
    for epoch in range(12):
        model.train();random.shuffle(rows[0]);losses=[]
        for i in range(0,len(rows[0]),8):
            ids,mask,tags=batch(tok,rows[0][i:i+8]);pred=model(ids.to(dev),mask.to(dev));loss=nn.functional.cross_entropy(pred.reshape(-1,len(LABELS)),tags.to(dev).reshape(-1),ignore_index=-100)
            opt.zero_grad();loss.backward();torch.nn.utils.clip_grad_norm_(model.parameters(),1.);opt.step();losses.append(float(loss.detach()))
        print(json.dumps(dict(epoch=epoch+1,loss=sum(losses)/len(losses))),flush=True)
    model.eval();nlu=NluModel('runs_nlu/model_context_scope_20261124');dp=[predict(model,tok,r,dev) for r in rows[1]]
    candidates=[]
    for threshold in (.5,.7,.9,.95):
        res=assess(rows[1],dp,nlu,threshold);counts=res['stats']['model'];candidates.append((counts.get('wrong',0)==0,counts.get('correct',0),-counts.get('wrong',0),threshold))
    threshold=max(candidates)[-1];(ROOT/'selection.json').write_text(json.dumps({'threshold':threshold,'dev_candidates':candidates,'rule':'zero wrong first, then correct coverage; dev only'},indent=2)+'\n')
    torch.save({'state':{k:v.cpu() for k,v in model.state_dict().items() if k.startswith('head.') or any(k.startswith('encoder.encoder.layer.'+str(i)+'.') for i in (10,11))},'labels':LABELS},ROOT/'delta.pt')
    tp=[predict(model,tok,r,dev) for r in rows[2]];res=assess(rows[2],tp,nlu,threshold);(ROOT/'results.json').write_text(json.dumps(res,ensure_ascii=False,indent=2)+'\n');print(json.dumps({k:v for k,v in res.items() if k!='rows'}),flush=True)
if __name__=='__main__':main()
