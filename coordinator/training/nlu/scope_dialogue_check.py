"""Recheck the final offline policy and real NLU confirmation replies from cached scope spans."""
import json
from eval.nlu.scope_finetune import ROOT
from eval.nlu.scope_threshold_study import OUT, evaluate
from eval.nlu.scope_dialogue import Dialogue
from ugv_coordinator.nlu import NluModel


def main():
    nlu=NluModel('runs_nlu/model_context_scope_20261124')
    selection=json.loads((OUT/'final_selection.json').read_text())
    high,low=selection['high'],selection['low']
    original=json.loads((ROOT/'results_stop_preserved.json').read_text())['rows']
    predictions=[r['predicted'] for r in original]
    result=evaluate(original,predictions,nlu,high,low)
    (OUT/'final_test_dialogue.json').write_text(json.dumps(result,ensure_ascii=False,indent=2)+'\n')
    interactions=[]
    for lang,yes,no,stop in [('en','Yes','No','Stop'),('vi','Đúng','Không','Dừng lại'),('ko','네','아니요','멈춰')]:
        chosen=next(i for i,r in enumerate(result['rows']) if r['lang']==lang and r['score']=='correct' and r['decision']['kind'] in ('confirm','clarify_candidate'))
        row,sp=original[chosen],predictions[chosen]
        for utterance,expected in [(yes,'confirmed_proposal'),(no,'clarify'),(stop,'stop')]:
            dialog=Dialogue(high,low)
            initial=dialog.handle(row['text'],lang,sp,nlu,0)
            response=dialog.handle(utterance,lang,[],nlu,1)
            interactions.append(dict(lang=lang,prompt=initial,reply=utterance,response=response,expected=expected,passed=response['kind']==expected,pending_cleared=dialog.pending is None))
    (OUT/'real_nlu_replies.json').write_text(json.dumps(interactions,ensure_ascii=False,indent=2)+'\n')
    diagnosis=json.loads((OUT/'diagnosis.json').read_text())
    for row in diagnosis['rows']:
        sel=[s for s in row['predicted'] if s['role']=='selected']
        if len(sel)==1:
            _,(outcome,call)=nlu.interpret(sel[0]['text'],row['lang'])
            row['leaf_outcome']=outcome
            row['leaf_call']=call
            row['leaf_correct']=outcome=='call' and call.get('direction')==row['gold']
    (OUT/'diagnosis_detailed.json').write_text(json.dumps(diagnosis,ensure_ascii=False,indent=2)+'\n')
    summary=json.loads((OUT/'final_summary.json').read_text())
    summary['test']={k:v for k,v in result.items() if k!='rows'}
    summary['real_nlu_replies']={'passed':sum(r['passed'] for r in interactions),'n':len(interactions)}
    (OUT/'final_summary.json').write_text(json.dumps(summary,ensure_ascii=False,indent=2)+'\n')
    print(json.dumps(summary,ensure_ascii=False),flush=True)

if __name__=='__main__':main()
