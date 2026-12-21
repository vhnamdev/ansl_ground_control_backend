# Vendored from multi_agent_ugv/ugv_ws/src/ugv_coordinator/ugv_coordinator/llm.py, copied 2026-11-30.
# Modifications: structured_chat takes keep_alive (team coordinator keeps the GCS model loaded: -1). No ROS dependency.
"""Streaming chat with a local LLM through ollama's HTTP API (stdlib only)."""
import json
import urllib.request

HOST = 'http://127.0.0.1:11434'


def stream_chat(messages, model='qwen3:4b-instruct', host=HOST, cancel=lambda: False, temperature=.2, num_ctx=4096,
                num_thread=0):
    """Yield content tokens as they arrive. 'think' is off: reasoning tokens would delay the first spoken word."""
    body = json.dumps({'model': model, 'messages': messages, 'stream': True, 'think': False, 'keep_alive': '30m',
                       'options': dict({'temperature': temperature, 'num_ctx': num_ctx},
                                       **({'num_thread': num_thread} if num_thread else {}))}).encode()
    req = urllib.request.Request(host + '/api/chat', data=body, headers={'Content-Type': 'application/json'})
    with urllib.request.urlopen(req, timeout=120) as r:
        for line in r:
            if cancel():
                break
            d = json.loads(line)
            piece = d.get('message', {}).get('content', '')
            if piece:
                yield piece
            if d.get('done'):
                break


def warm_up(model='qwen3:4b-instruct', host=HOST, num_thread=0, system=False):
    """Load the model into memory so the first real request is fast. system=True sends the coordinator's system
    prompt, so the server's prompt cache holds it (on a CPU-only vehicle the first question took 37 s without)."""
    msgs = [{'role': 'user', 'content': 'hi'}]
    if system:
        from .prompt import SYSTEM
        msgs = [{'role': 'system', 'content': SYSTEM}] + msgs
    for _ in stream_chat(msgs, model=model, host=host, num_thread=num_thread):
        pass


def structured_chat(messages,schema,model='qwen3:1.7b',host=HOST,cancel=lambda:False,num_thread=3,keep_alive='30m',timeout=30):
    """Constrained JSON generation for control proposals, separate from streamed spoken chat."""
    if cancel(): return None
    body=json.dumps(dict(model=model,messages=messages,stream=False,think=False,format=schema,keep_alive=keep_alive,
                         options=dict(temperature=0.,num_ctx=4096,num_predict=512,num_thread=num_thread))).encode()
    request=urllib.request.Request(host+'/api/chat',data=body,headers={'Content-Type':'application/json'})
    with urllib.request.urlopen(request,timeout=timeout) as response:
        answer=json.load(response)
    if cancel(): return None
    return json.loads(answer['message']['content'])
