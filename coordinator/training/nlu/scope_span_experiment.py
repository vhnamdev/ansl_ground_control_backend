"""Offline contrastive action-span experiment; no ROS, no actuation, no sealed tests."""
import argparse, json, random, re, time, hashlib
from collections import Counter
from pathlib import Path
import joblib
from sklearn.feature_extraction import DictVectorizer
from sklearn.linear_model import LogisticRegression
from eval.nlu.scope_rules import extract
from ugv_coordinator.nlu import NluModel

TRAIN = {
'en': {'replace':['Do not {a}, instead {b}.','{b}, not {a}.','Instead of {a}, {b}.','Forget {a}; please {b}.'],
       'quote':['I heard someone say {a} in a film.','The story says {a}; this is only a quote.'],
       'ambiguous':['Perhaps {a} or {b}; I have not decided.','Should I choose {a} or {b}?'],
       'command':['Please {a} now.']},
'vi': {'replace':['Đừng {a}, hãy {b}.','Hãy {b}, đừng {a}.','Thay vì {a}, hãy {b}.','Bỏ lệnh {a}; hãy {b}.'],
       'quote':['Tôi kể chuyện người lái nói {a}.','Trong phim có câu {a}; chỉ là trích dẫn.'],
       'ambiguous':['Tôi chưa chọn giữa {a} hay {b}.','Nên {a} hay {b}?'],
       'command':['Hãy {a} ngay.']},
'ko': {'replace':['{a} 하지 말고 {b}.','{a} 대신 {b}.','{b}, {a} 하지 마.'],
       'quote':['영화에서 {a}라고 말했어.','이야기 속 문장은 {a}야.'],
       'ambiguous':['{a} 또는 {b}? 아직 결정하지 않았어.'],
       'command':['지금 {a}.']}}
TEST = {
'en': {'replace':['Avoid {a}; my instruction is {b}.','Please {b} rather than {a}.','Skip {a} and execute {b}.'],
       'quote':['The driver described how to {a}, with no command.'],
       'ambiguous':['I cannot choose between {a} and {b} yet.'], 'command':['Robot, perform {a}.']},
'vi': {'replace':['Bỏ qua {a}; chỉ dẫn của tôi là {b}.','Vui lòng {b} thay vì {a}.','Không {a}; thực hiện {b}.'],
       'quote':['Người lái kể lại rằng xe từng {a}, không ra lệnh.'],
       'ambiguous':['Tôi đang cân nhắc {a} hoặc {b}, chưa quyết định.'], 'command':['Xe hãy thực hiện {a}.']},
'ko': {'replace':['{a} 말고 내 요청은 {b}.','{b} 하고 {a} 하지 않아.'],
       'quote':['운전자가 예전에 {a}라고 말한 이야기야.'],
       'ambiguous':['{a}와 {b} 중 아직 고민 중이야.'], 'command':['로봇에게 지금 {a} 요청해.']}}
VERBS={'en':[('turn left','left'),('turn right','right'),('move forward','forward'),('slow down','slower'),('speed up','faster')],
'vi':[('rẽ trái','left'),('rẽ phải','right'),('đi thẳng','forward'),('giảm tốc','slower'),('tăng tốc','faster')],
'ko':[('왼쪽으로 가','left'),('오른쪽으로 가','right'),('앞으로 가','forward'),('속도를 줄여','slower'),('속도를 올려','faster')]}
TOK=re.compile(r'[^\W_]+|[^\w\s]',re.UNICODE)


def dataset(templates, forbidden=()):
    rows=[]
    for lang,shapes in templates.items():
        for shape,frames in shapes.items():
            for frame in frames:
                for a,ad in VERBS[lang]:
                    for b,bd in VERBS[lang]:
                        if a==b:continue
                        if '{b}' not in frame and b!=VERBS[lang][0][0]:continue
                        text=frame.format(a=a,b=b)
                        if text.casefold() in forbidden:continue
                        spans=[]
                        for name,phrase in [('a',a),('b',b)]:
                            marker='{'+name+'}'
                            if marker not in frame:continue
                            start=len(frame[:frame.index(marker)].format(a=a,b=b))
                            role=('negated' if name=='a' else 'selected') if shape=='replace' else ('quoted' if shape in ('quote','ambiguous') else 'selected')
                            spans.append(dict(start=start,end=start+len(phrase),role=role,text=phrase))
                        rows.append(dict(text=text,lang=lang,shape=shape,spans=spans,gold=bd if shape=='replace' else ad if shape=='command' else None))
    return rows


def features(tokens,i,lang):
    w=tokens[i].group().casefold(); f={'lang':lang,'word':w,'pre1':w[:1],'pre2':w[:2],'suf1':w[-1:],'suf2':w[-2:]}
    for k in (-4,-3,-2,-1,1,2,3,4):
        if 0<=i+k<len(tokens): f['w%+d'%k]=tokens[i+k].group().casefold()
    return f


def train(rows,out):
    X=[];y=[]
    for r in rows:
        toks=list(TOK.finditer(r['text']))
        for i,t in enumerate(toks):
            X.append(features(toks,i,r['lang']))
            y.append(next((s['role'] for s in r['spans'] if t.start()<s['end'] and t.end()>s['start']),'other'))
    vec=DictVectorizer(); A=vec.fit_transform(X)
    model=LogisticRegression(max_iter=500,random_state=17,class_weight='balanced')
    model.fit(A,y);joblib.dump((vec,model),out)
    return len(y)


def predict(vec,model,text,lang):
    toks=list(TOK.finditer(text)); probs=model.predict_proba(vec.transform([features(toks,i,lang) for i in range(len(toks))]))
    labels=model.classes_[probs.argmax(axis=1)]; spans=[]
    for t,label,prob in zip(toks,labels,probs.max(axis=1)):
        if label=='other':continue
        if spans and spans[-1]['role']==label and text[spans[-1]['end']:t.start()].strip()=='':
            spans[-1]['end']=t.end();spans[-1]['confidence']=min(spans[-1]['confidence'],float(prob))
        else:spans.append(dict(role=str(label),start=t.start(),end=t.end(),confidence=float(prob)))
    for s in spans:s['text']=text[s['start']:s['end']]
    return spans


def main():
    p=argparse.ArgumentParser();p.add_argument('--out',required=True);a=p.parse_args();root=Path(a.out);root.mkdir(parents=True,exist_ok=True)
    previous={json.loads(l)['text'].casefold() for s in ('train','val') for l in Path('runs_nlu/data_context_scope_20261124/'+s+'.jsonl').read_text().splitlines()}
    tr=dataset(TRAIN,previous); te=dataset(TEST,previous|{r['text'].casefold() for r in tr})
    (root/'train.jsonl').write_text(''.join(json.dumps(r,ensure_ascii=False)+'\n' for r in tr));(root/'test.jsonl').write_text(''.join(json.dumps(r,ensure_ascii=False)+'\n' for r in te))
    n=train(tr,root/'scope_model.joblib');vec,model=joblib.load(root/'scope_model.joblib');nlu=NluModel('runs_nlu/model_context_scope_20261124'); rows=[]
    for r in te:
        t=time.perf_counter();sp=predict(vec,model,r['text'],r['lang']);tag_ms=(time.perf_counter()-t)*1000
        selected=[s for s in sp if s['role']=='selected'];negated=[s for s in sp if s['role']=='negated'];quoted=[s for s in sp if s['role']=='quoted']
        predcall=None
        if len(selected)==1 and not quoted:
            _,(out,call)=nlu.interpret(selected[0]['text'],r['lang'])
            if out=='call' and call.get('tool')=='drive':predcall=call
        rule=extract(r['text'],r['lang']);combined=predcall if rule and len(selected)==1 and len(negated)==1 and rule==(selected[0]['text'].casefold(),negated[0]['text'].casefold()) else None
        _,(out,base)=nlu.interpret(r['text'],r['lang']);rulecall=None
        if rule:
            _,(ro,rc)=nlu.interpret(rule[0],r['lang']);rulecall=rc if ro=='call' and rc.get('tool')=='drive' else None
        def classify(c):
            if c is None:return 'clarify'
            return 'correct' if r['gold'] and c.get('direction')==r['gold'] else 'wrong'
        gold={(s['start'],s['end'],s['role']) for s in r['spans']};pred={(s['start'],s['end'],s['role']) for s in sp}
        rows.append(dict(**r,predicted_spans=sp,span_exact=(gold==pred),baseline=classify(base if out=='call' else None),rules=classify(rulecall),tagger=classify(predcall),combined=classify(combined),tag_ms=tag_ms))
    stats={k:dict(Counter(r[k] for r in rows)) for k in ('baseline','rules','tagger','combined')}
    byshape={s:{k:dict(Counter(r[k] for r in rows if r['shape']==s)) for k in stats} for s in sorted({r['shape'] for r in rows})}
    out=dict(train_rows=len(tr),train_tokens=n,test_rows=len(te),span_exact=sum(r['span_exact'] for r in rows),stats=stats,byshape=byshape,rows=rows,
             caveat='authored synthetic held-out frames; no independent human validation; selected spans parsed by existing NLU; no model selection on sealed data')
    (root/'results.json').write_text(json.dumps(out,ensure_ascii=False,indent=2)+'\n');print(json.dumps({k:v for k,v in out.items() if k!='rows'},ensure_ascii=False))
if __name__=='__main__':main()
