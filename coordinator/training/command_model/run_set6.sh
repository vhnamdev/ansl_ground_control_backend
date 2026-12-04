#!/bin/bash
# Sixth set, scored once (spec 2026-11-16 trained command model, 4). Desktop: models on the CPU (OpenVINO), LLMs in
# the local ollama (GPU). Headline model: minilm_v2_s0; seeds 1-2 for the model-only and parser->model conditions.
set -e
cd "$(dirname "$0")/../.."
M=${M:-$HOME/hoang_nam_workplace/multi_agent_ugv/command_models}
PY=${PY:-$HOME/miniconda3/envs/multi_agent_ugv/bin/python}
D=eval/data/decomposition_test6_60.jsonl; O=eval/results/command_model_test6; mkdir -p $O
sha256sum $D
run() { name=$1; shift; echo "== $name"; $PY eval/decomposition_bench.py --data $D --out $O/$name.json "$@" 2>&1 | grep -E "^(all|en |vi |ko |paths)"; }
run parser_only --parser-only
for s in 0 1 2; do
  run model_only_s$s --model-only --command-model $M/minilm_v2_s$s
  run parser_model_s$s --parser-only --command-model $M/minilm_v2_s$s
done
run parser_model_llm4b --parser-first --command-model $M/minilm_v2_s0 --model qwen3:4b-instruct
run parser_llm4b --parser-first --model qwen3:4b-instruct
run parser_llm1.7b --parser-first --model qwen3:1.7b
run parser_model_llm1.7b --parser-first --command-model $M/minilm_v2_s0 --model qwen3:1.7b
