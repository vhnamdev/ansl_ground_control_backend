"""Plot descriptive context-development results; these are not independent test estimates."""
import argparse
import json
from pathlib import Path
import matplotlib
matplotlib.use('Agg')
import matplotlib.pyplot as plt
import numpy as np


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument('--results', nargs='+', required=True)
    ap.add_argument('--labels', nargs='+', required=True)
    ap.add_argument('--out', required=True)
    a = ap.parse_args()
    if len(a.results) != len(a.labels):
        ap.error('each result needs a label')
    names = ['narration', 'command', 'replacement', 'mixed', 'ambiguous', 'stop_context', 'quoted_stop', 'speed_noise']
    fig, axes = plt.subplots(2, 1, figsize=(12, 8), sharex=True)
    width = .8 / len(a.results)
    for i, (file, label) in enumerate(zip(a.results, a.labels)):
        g = json.loads(Path(file).read_text())['groups']
        x = np.arange(len(names)) + (i - (len(a.results)-1)/2)*width
        values = [g['shape=context_'+n] for n in names]
        axes[0].bar(x, [100*v['accuracy'] for v in values], width, label=label)
        axes[1].bar(x, [v['wrong_call'] for v in values], width, label=label)
    axes[0].set_ylabel('Exact response/call accuracy (%)')
    axes[0].set_ylim(0, 105)
    axes[1].legend(loc='upper right')
    axes[1].set_ylabel('Wrong proposals (any tool)')
    axes[1].set_xticks(np.arange(len(names)))
    axes[1].set_xticklabels([n.replace('_', '\n') for n in names])
    fig.suptitle('Context learning: generated development only\n900 rows / 432 unique phrases; no voice or NUC acceptance')
    fig.tight_layout()
    fig.savefig(a.out, dpi=160)


if __name__ == '__main__':
    main()
