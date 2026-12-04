"""Diagnose abstentions, select thresholds on dev only, and assess an offline confirmation policy."""
import argparse
import hashlib
import json
from collections import Counter
from pathlib import Path
import torch
from eval.nlu.scope_finetune import ROOT, Model, predict, tokenizer
from eval.nlu.scope_dialogue import decide
from ugv_coordinator.nlu import NluModel

OUT=ROOT.parent/'threshold_dialogue'
PROTOCOL={'thresholds':[.3,.5,.7,.8,.9,.95], 'high_dev_wrong_proposal_fraction_max':0.,
          'low_dev_wrong_proposal_fraction_max':.02,
          'selection':'most correct proposals within dev budget; ties fewer wrong, then higher threshold',
          'note':'Exploratory budgets for proposals requiring user confirmation, not execution permissions or calibrated probabilities. Old test is reused development evidence; no sealed evaluation.'}


def evaluate(rows, predictions, nlu, high, low):
    details=[]
    for row, spans in zip(rows, predictions):
        d=decide(row['text'],row['lang'],spans,nlu,high,low)
        call=d.get('proposal')
        action=('stop' if call.get('tool')=='stop' else call.get('direction')) if call else None
        score=('correct' if row['gold'] is not None and action==row['gold'] else 'wrong') if call else 'clarify'
        details.append(dict(text=row['text'],lang=row['lang'],shape=row['shape'],gold=row['gold'],decision=d,score=score))
    counts=Counter(r['score'] for r in details)
    return dict(n=len(rows),stats=dict(counts),kinds=dict(Counter(r['decision']['kind'] for r in details)),
                positive=dict(Counter(r['score'] for r in details if r['gold'] is not None)),
                negative=dict(Counter(r['score'] for r in details if r['gold'] is None)),rows=details)


def choose(sweep, budget):
    allowed=[r for r in sweep if r['stats'].get('wrong',0)/max(1,r['stats'].get('wrong',0)+r['stats'].get('correct',0)) <= budget]
    return max(allowed,key=lambda r:(r['stats'].get('correct',0),-r['stats'].get('wrong',0),r['threshold']))['threshold']


def main():
    ap=argparse.ArgumentParser()
    ap.add_argument('--reuse-dev',action='store_true',help='Reuse cached dev predictions; retain initial protocol and results.')
    args=ap.parse_args()
    OUT.mkdir(exist_ok=args.reuse_dev)
    (OUT/('final_protocol.json' if args.reuse_dev else 'protocol.json')).write_text(json.dumps(PROTOCOL,indent=2)+'\n')
    torch.set_num_threads(2)
    nlu=NluModel('runs_nlu/model_context_scope_20261124')
    dev=[json.loads(line) for line in (ROOT/'dev.jsonl').read_text().splitlines()]
    if args.reuse_dev:
        previous_selection=json.loads((OUT/'selection.json').read_text())
        assert hashlib.sha256((ROOT/'dev.jsonl').read_bytes()).hexdigest()==previous_selection['dev_sha256']
        preds=json.loads((OUT/'dev_predictions.json').read_text())
    else:
        model=Model().eval();delta=torch.load(ROOT/'delta.pt',weights_only=True)
        status=model.load_state_dict(delta['state'],strict=False)
        assert not status.unexpected_keys
        assert all(k.startswith('encoder.') and not k.startswith(('encoder.encoder.layer.10.','encoder.encoder.layer.11.')) for k in status.missing_keys)
        tok=tokenizer()
        preds=[predict(model,tok,r,'cpu') for r in dev]
        (OUT/'dev_predictions.json').write_text(json.dumps(preds,ensure_ascii=False,indent=2)+'\n')
    sweep=[]
    for threshold in PROTOCOL['thresholds']:
        res=evaluate(dev,preds,nlu,threshold,threshold)
        sweep.append(dict(threshold=threshold,**{k:v for k,v in res.items() if k!='rows'}))
    high=choose(sweep,PROTOCOL['high_dev_wrong_proposal_fraction_max'])
    low=min(high,choose(sweep,PROTOCOL['low_dev_wrong_proposal_fraction_max']))
    selection=dict(high=high,low=low,sweep=sweep,dev_sha256=hashlib.sha256((ROOT/'dev.jsonl').read_bytes()).hexdigest())
    (OUT/('final_selection.json' if args.reuse_dev else 'selection.json')).write_text(json.dumps(selection,indent=2)+'\n')
    print(json.dumps(selection),flush=True)
    previous=json.loads((ROOT/'results_stop_preserved.json').read_text())
    rows=[{k:v for k,v in r.items() if k not in ('predicted','span_exact','baseline','rules','model','combined')} for r in previous['rows']]
    preds=[r['predicted'] for r in previous['rows']]
    old=evaluate(rows,preds,nlu,.9,.9)
    failures=[]
    for r, old_row in zip(old['rows'],previous['rows']):
        if r['gold'] is not None and old_row['combined']=='clarify':
            failures.append(dict(**r,baseline=old_row['baseline'],predicted=old_row['predicted']))
    diagnosis=dict(n=len(failures),reasons=dict(Counter(r['decision']['reason'] for r in failures)),
                   baseline_correct_n=sum(r['baseline']=='correct' for r in failures),
                   by_language=dict(Counter(r['lang'] for r in failures)),rows=failures)
    (OUT/'diagnosis.json').write_text(json.dumps(diagnosis,ensure_ascii=False,indent=2)+'\n')
    high_only=evaluate(rows,preds,nlu,high,high)
    (OUT/'high_only.json').write_text(json.dumps(high_only,ensure_ascii=False,indent=2)+'\n')
    res=evaluate(rows,preds,nlu,high,low)
    (OUT/('final_test_dialogue.json' if args.reuse_dev else 'test_dialogue.json')).write_text(json.dumps(res,ensure_ascii=False,indent=2)+'\n')
    summary=dict(thresholds=dict(high=high,low=low),diagnosis={k:v for k,v in diagnosis.items() if k!='rows'},
                 test={k:v for k,v in res.items() if k!='rows'}, high_only={k:v for k,v in high_only.items() if k!='rows'})
    (OUT/('final_summary.json' if args.reuse_dev else 'summary.json')).write_text(json.dumps(summary,ensure_ascii=False,indent=2)+'\n')
    print(json.dumps(summary,ensure_ascii=False),flush=True)

if __name__=='__main__':main()
