# Vendored from multi_agent_ugv/ugv_ws/src/ugv_coordinator/ugv_coordinator/scope_runtime.py, copied 2026-11-30.
# Modifications: none to logic; only the package name in the (relative) imports is unchanged. No ROS dependency.
"""CPU OpenVINO scope tagging and clarification adapter for ControlDialogue; no motor transport."""
import json
import threading
from pathlib import Path
import numpy as np
from .nlu_dialogue import NluInterpreter, reply_text
from .scope_policy import decide, clarification
from .quantities import grounded_call


class ScopeEncoder:
    def __init__(self, path):
        import openvino as ov
        from tokenizers import Tokenizer
        path=Path(path)
        self.config=json.loads((path/'scope.json').read_text())
        self.labels=self.config['labels']
        self.tok=Tokenizer.from_file(str(path/'tokenizer.json'))
        self.net=ov.Core().compile_model(str(path/'model.xml'),'CPU',
                                       {'INFERENCE_NUM_THREADS':2,'INFERENCE_PRECISION_HINT':'f32'})

    def predict(self, text):
        encoded=self.tok.encode(text)
        if len(encoded.ids)>128:
            raise ValueError('scope input exceeds 128 tokens; do not truncate a possible negation')
        ids=np.array([encoded.ids],dtype=np.int64)
        logits=self.net({'input_ids':ids,'attention_mask':np.ones_like(ids)})[0][0]
        exp=np.exp(logits-logits.max(axis=-1,keepdims=True));probs=exp/exp.sum(axis=-1,keepdims=True)
        spans=[]
        for (a,b),prob in zip(encoded.offsets,probs):
            if a==b:continue
            k=int(prob.argmax());role=self.labels[k];confidence=float(prob[k])
            if role=='other':continue
            if not np.isfinite(confidence):raise ValueError('nonfinite scope score')
            if spans and spans[-1]['role']==role and not text[spans[-1]['end']:a].strip():
                spans[-1]['end']=b;spans[-1]['confidence']=min(spans[-1]['confidence'],confidence)
            else:spans.append(dict(start=a,end=b,role=role,confidence=confidence))
        for span in spans:span['text']=text[span['start']:span['end']]
        return spans


class ScopeInterpreter:
    def __init__(self, model, encoder):
        self.model,self.encoder=model,encoder
        self.base=NluInterpreter(model)
        self.lock=threading.Lock()

    def warm(self,cancel=lambda:False):
        with self.lock:
            self.model.interpret('Stop')
            self.encoder.predict('Go forward')

    def __call__(self,text,state,lang,active,history,pending,cancel):
        with self.lock:
            if cancel():return None,{}
            first=self.model.interpret(text,lang,active)
            pred,(outcome,value)=first
            # Scope was evaluated only for driving. Other mission tools keep their existing NLU assembler.
            if outcome=='yes' or (outcome=='call' and value.get('tool')!='drive'):
                return self.base(text,state,lang,active,history,pending,cancel)
            spans=self.encoder.predict(text)
            class Cached:
                def interpret(inner,utterance,language):
                    return first if utterance==text and language==lang else self.model.interpret(utterance,language,active)
            d=decide(text,lang,spans,Cached(),self.encoder.config['high'],self.encoder.config['low'])
            if cancel():return None,{}
            trace=dict(route='nlu_scope',original_text=text,scope=d,spans=spans)
            kind=d['kind']
            if kind=='yes':
                return dict(decision='confirm' if pending else 'reject',call=None,reply=reply_text('confirmed' if pending else 'nothing_pending',lang)),trace
            if kind=='no':
                return dict(decision='cancel',call=None,reply=reply_text('cancelled',lang)),trace
            if kind=='stop':return dict(decision='command',call=d['proposal'],reply=reply_text('stop',lang)),trace
            if kind in ('confirm','clarify_candidate'):
                try:call=grounded_call(d['proposal'],text)
                except ValueError:
                    d=clarification('numeric_grounding',lang)
                    return dict(decision='clarify',call=None,reply=d['prompt']),dict(trace,grounding_rejected=True)
                return dict(decision='clarify',call=call,reply=d['prompt']),trace
            return dict(decision='clarify',call=None,reply=d['prompt']),trace
