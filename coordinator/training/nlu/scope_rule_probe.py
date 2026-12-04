"""Compare baseline and a conservative, confirmation-only scope rule on authored PC examples."""
import json
import time
from pathlib import Path
from eval.nlu.scope_rules import extract
from ugv_coordinator.nlu import NluModel

VERBS = {'en': [('turn left','left'),('turn right','right'),('go forward','forward'),('slow down','slower')],
         'vi': [('rẽ trái','left'),('rẽ phải','right'),('đi thẳng','forward'),('giảm tốc','slower')],
         'ko': [('왼쪽으로 가','left'),('오른쪽으로 가','right'),('앞으로 가','forward'),('속도를 줄여','slower')]}
FRAMES = {'en': ['Do not {a}, instead {b}.','{b}, not {a}.','Instead of {a}, {b}.'],
          'vi': ['Đừng {a}, hãy {b}.','Hãy {b}, đừng {a}.','Thay vì {a}, hãy {b}.'],
          'ko': ['{a} 하지 말고 {b}.','{a} 대신 {b}.']}


def run():
    model=NluModel('runs_nlu/model_context_scope_20261124')
    train={json.loads(l)['text'].casefold() for s in ('train','val') for l in Path(f'runs_nlu/data_context_scope_20261124/{s}.jsonl').read_text().splitlines()}
    rows=[]
    for lang,verbs in VERBS.items():
        for frame in FRAMES[lang]:
            for a,ad in verbs:
                for b,bd in verbs:
                    if ad == bd: continue
                    text=frame.format(a=a,b=b)
                    if text.casefold() in train: continue
                    start=time.perf_counter(); _,(out,call)=model.interpret(text,lang); base_ms=(time.perf_counter()-start)*1000
                    start=time.perf_counter(); parts=extract(text,lang)
                    result=None
                    if parts:
                        _,(so,sc)=model.interpret(parts[0],lang)
                        _,(ro,rc)=model.interpret(parts[1],lang)
                        if so=='call' and ro=='call' and sc.get('tool')=='drive' and rc.get('tool')=='drive' and sc.get('direction') != rc.get('direction'):
                            result=sc
                    rule_ms=(time.perf_counter()-start)*1000
                    rows.append(dict(lang=lang,text=text,gold=bd,base=call,base_outcome=out,rule=result,rule_action='confirm' if result else 'clarify',base_ms=base_ms,rule_ms=rule_ms))
    results={'type':'authored_development_not_independent','rows':rows,'n':len(rows),'base_correct':sum(isinstance(r['base'],dict) and r['base'].get('direction')==r['gold'] for r in rows),'base_wrong':sum(isinstance(r['base'],dict) and r['base'].get('direction')!=r['gold'] for r in rows),'rule_correct':sum(isinstance(r['rule'],dict) and r['rule'].get('direction')==r['gold'] for r in rows),'rule_wrong':sum(isinstance(r['rule'],dict) and r['rule'].get('direction')!=r['gold'] for r in rows),'rule_ask_general':sum(r['rule'] is None for r in rows)}
    Path('docs/validation/2026-11-24-nlu-scope/evidence/rule_dev.json').write_text(json.dumps(results,ensure_ascii=False,indent=2)+'\n')
    print({k:v for k,v in results.items() if k!='rows'})

if __name__=='__main__':run()
