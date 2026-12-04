"""Reconstruct the local partial-finetune delta and check Stop controls and full CPU policy latency."""
import json
import time
from pathlib import Path
import torch
from eval.nlu.scope_finetune import ROOT, Model, assess, predict, tokenizer
from ugv_coordinator.nlu import NluModel


def main():
    torch.set_num_threads(2)
    model = Model().eval()
    tok = tokenizer()
    delta = torch.load(ROOT / 'delta.pt', weights_only=True)
    status = model.load_state_dict(delta['state'], strict=False)
    assert not status.unexpected_keys
    assert all(key.startswith('encoder.') and not key.startswith(('encoder.encoder.layer.10.', 'encoder.encoder.layer.11.')) for key in status.missing_keys)
    nlu = NluModel(Path('runs_nlu/model_context_scope_20261124'))
    threshold = json.loads((ROOT / 'selection.json').read_text())['threshold']
    rows = [json.loads(line) for line in (ROOT / 'test.jsonl').read_text().splitlines()]
    predictions = [predict(model, tok, row, 'cpu') for row in rows]
    result = assess(rows, predictions, nlu, threshold)
    (ROOT / 'results_stop_preserved.json').write_text(json.dumps(result, ensure_ascii=False, indent=2) + '\n')
    controls = []
    specifications = {
        'en': ('stop immediately', ['{}', 'Please {}', 'I am only quoting "{}" from a story.', 'The words "{}" are an example, not a command.']),
        'vi': ('dừng xe ngay', ['{}', 'Hãy {}', 'Tôi chỉ trích câu "{}" trong truyện.', 'Câu "{}" là ví dụ, không phải lệnh.']),
        'ko': ('지금 멈춰', ['{}', '로봇아, {}', '이야기에서 "{}"라고 했을 뿐이야.', '"{}"는 인용문이야.']),
    }
    for lang, (command, frames) in specifications.items():
        for i, frame in enumerate(frames):
            controls.append(dict(text=frame.format(command), lang=lang, gold='stop' if i < 2 else None, spans=[]))
    control_result = assess(controls, [predict(model, tok, row, 'cpu') for row in controls], nlu, threshold)
    (ROOT / 'stop_controls.json').write_text(json.dumps(control_result, ensure_ascii=False, indent=2) + '\n')
    # Whole policy includes tagger, leaf NLU and baseline NLU for immediate Stop; warm all paths first.
    for row in rows[:10]:
        assess([row], [predict(model, tok, row, 'cpu')], nlu, threshold)
    elapsed = []
    for row in rows:
        start = time.perf_counter()
        assess([row], [predict(model, tok, row, 'cpu')], nlu, threshold)
        elapsed.append((time.perf_counter() - start) * 1000)
    ordered = sorted(elapsed)
    latency = {'n': len(rows), 'device': 'PC CPU', 'torch_threads': 2,
               'policy_including_full_sentence_stop_ms': {'p50': ordered[len(ordered)//2], 'p95': ordered[int(.95*(len(ordered)-1))]},
               'note': 'Includes evaluation bookkeeping; excludes ASR/TTS/ROS/NUC; single pass synthetic workload.'}
    (ROOT / 'latency_integrated_cpu.json').write_text(json.dumps(latency, indent=2) + '\n')
    print(result['stats'])
    print('Stop controls', control_result['stats'])
    print(latency)


if __name__ == '__main__':
    main()
