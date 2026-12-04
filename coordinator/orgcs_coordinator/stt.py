"""Speech-to-text for POST /v2/transcribe: text only, never interprets or executes.
load_stt is vendored from multi_agent_ugv/ugv_ws/src/ugv_coordinator/ugv_coordinator/voice.py (load_stt, faster-whisper
branch; read-only source): large-v3-turbo float16 on CUDA, else small int8 on CPU. Needs faster_whisper (conda env
multi_agent_ugv, not the system python)."""
import ctypes
import glob
import io
import os
import threading
import time

MIC_RATE = 16000
LANGS = ('vi', 'en', 'ko')
MAX_BYTES = 5 * 1024 * 1024
MAX_SECONDS = 30.0
CUBLAS12 = os.path.join(os.path.expanduser('~/hoang_nam_workplace/multi_agent_ugv/voice_models'),
                        'cuda12', 'nvidia', 'cublas', 'lib')


def load_stt(name, device='auto'):
    from faster_whisper import WhisperModel
    import numpy as np
    if device in ('auto', 'cuda'):
        try:
            for lib in ('libcublasLt.so.12', 'libcublas.so.12'):        # preload: ctranslate2 dlopens them by name
                path = os.path.join(CUBLAS12, lib)
                if os.path.exists(path):
                    ctypes.CDLL(path, mode=ctypes.RTLD_GLOBAL)
            for path in sorted(glob.glob(os.path.join(os.path.dirname(np.__file__), '..', 'nvidia', 'cudnn', 'lib',
                                                      'libcudnn*.so.9'))):
                ctypes.CDLL(path, mode=ctypes.RTLD_GLOBAL)
            m = WhisperModel(name or 'large-v3-turbo', device='cuda', compute_type='float16')
            segs, _ = m.transcribe(np.zeros(MIC_RATE, np.float32), beam_size=1, language='en')
            list(segs)           # inference is lazy; finish the warm-up before reporting GPU ready
            return m, f"{name or 'large-v3-turbo'} on the GPU"
        except Exception as e:
            if device == 'cuda':
                raise
            print(f'GPU speech recognition unavailable ({e}); using the CPU', flush=True)
    return WhisperModel('small', device='cpu', compute_type='int8'), 'small on the CPU'


class Stt:
    """Lazy, thread-safe single load. `loader(name) -> (model, desc)` is injectable for tests."""

    def __init__(self, cfg, loader=None):
        self.off = cfg.stt == 'off'
        self.name, self.loader, self.model, self.lock = cfg.stt_model, loader or load_stt, None, threading.Lock()

    def _get(self):
        with self.lock:
            if self.model is None:
                self.model = self.loader(self.name)[0]
            return self.model

    def transcribe(self, data, lang='auto'):
        """-> {text, lang, seconds, ms}. data: raw audio bytes (webm/opus, wav, ...; decoded by PyAV)."""
        if lang not in LANGS + ('auto',):
            raise ValueError('lang must be vi, en, ko or auto')
        t0 = time.time()
        model = self._get()
        with self.lock:                        # one inference at a time on the shared model
            segs, info = model.transcribe(io.BytesIO(data), beam_size=1, language=None if lang == 'auto' else lang,
                                          vad_filter=True, condition_on_previous_text=False)   # VAD: no speech -> no text (Whisper invents captions on noise)
            if float(getattr(info, 'duration', 0.) or 0.) > MAX_SECONDS:     # duration is known before decoding
                raise OverflowError('audio longer than %d s' % MAX_SECONDS)
            text = ' '.join(s.text.strip() for s in segs).strip()
        seconds = float(getattr(info, 'duration', 0.) or 0.)
        found = str(getattr(info, 'language', '') or '')
        if lang == 'auto' and found not in LANGS:   # Whisper guessed a language outside vi/en/ko: redo with the likeliest
            probs = dict(getattr(info, 'all_language_probs', None) or [])
            lang = max(LANGS, key=lambda k: probs.get(k, 0.)) if probs else 'en'
            with self.lock:
                segs, _ = model.transcribe(io.BytesIO(data), beam_size=1, language=lang, vad_filter=True,
                                         condition_on_previous_text=False)
                text = ' '.join(s.text.strip() for s in segs).strip()
        else:
            lang = lang if lang != 'auto' else found
        return dict(text=text, lang=lang, seconds=round(seconds, 2), ms=int((time.time() - t0) * 1000))
