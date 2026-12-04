import io
import math
import os
import struct
import threading
import unittest
import wave
from types import SimpleNamespace

from orgcs_coordinator.config import Config
from orgcs_coordinator.stt import MAX_BYTES, Stt
from tests.v2_rig import Server


class FakeModel:
    def __init__(self, text='giải cứu khu này', lang='vi', duration=2.0, probs=None):
        self.text, self.lang, self.duration, self.probs, self.calls = text, lang, duration, probs, []

    def transcribe(self, audio, **kw):
        self.calls.append((audio.read(4), kw))
        info = SimpleNamespace(language=self.lang, duration=self.duration, all_language_probs=self.probs)
        return iter([SimpleNamespace(text=' ' + self.text + ' ')]), info


def stt(model, loads=None):
    def loader(name):
        if loads is not None:
            loads.append(name)
        return model, 'fake'
    return Stt(Config(), loader=loader)


class Transcribe(unittest.TestCase):
    def test_text_only_and_lang_passthrough(self):
        m = FakeModel()
        out = stt(m).transcribe(b'RIFFxxxx', 'vi')
        self.assertEqual((out['text'], out['lang'], out['seconds']), ('giải cứu khu này', 'vi', 2.0))
        self.assertIn('ms', out)
        self.assertEqual(m.calls[0][1]['language'], 'vi')
        self.assertEqual(set(out), {'text', 'lang', 'seconds', 'ms'})

    def test_auto_keeps_vi_en_ko_else_picks_likeliest(self):
        self.assertEqual(stt(FakeModel(lang='ko')).transcribe(b'x', 'auto')['lang'], 'ko')
        m = FakeModel(lang='de', probs=[('vi', .2), ('en', .1), ('ko', .05), ('de', .6)])
        out = stt(m).transcribe(b'x', 'auto')
        self.assertEqual((out['lang'], len(m.calls), m.calls[1][1]['language']), ('vi', 2, 'vi'))
        self.assertEqual(stt(FakeModel(lang='fr')).transcribe(b'x')['lang'], 'en')

    def test_bad_lang_and_too_long(self):
        with self.assertRaises(ValueError):
            stt(FakeModel()).transcribe(b'x', 'de')
        with self.assertRaises(OverflowError):
            stt(FakeModel(duration=31)).transcribe(b'x', 'en')

    def test_lazy_single_load_thread_safe(self):
        loads = []
        s = stt(FakeModel(), loads)
        self.assertEqual(loads, [])
        ts = [threading.Thread(target=s.transcribe, args=(b'x', 'en')) for _ in range(8)]
        [t.start() for t in ts]
        [t.join() for t in ts]
        self.assertEqual(loads, ['large-v3-turbo'])


class Http(unittest.TestCase):
    def setUp(self):
        self.s = None

    def tearDown(self):
        if self.s:
            self.s.close()

    def serve(self, stt_obj, **cfg):
        self.s = Server(Config(addr='127.0.0.1:0', **cfg), stt=stt_obj)
        return self.s

    def test_ok_returns_text_and_never_interprets(self):
        s = self.serve(stt(FakeModel()))
        c, r = s.post('/v2/transcribe?lang=vi', None, raw=b'\x1aE\xdf\xa3webm', headers={'Content-Type': 'audio/webm;codecs=opus'})
        self.assertEqual((c, r['text'], r['lang']), (200, 'giải cứu khu này', 'vi'))
        self.assertEqual(set(r), {'text', 'lang', 'seconds', 'ms'})            # no proposals, no goal: text only

    def test_limits_and_errors(self):
        s = self.serve(stt(FakeModel(duration=40)))
        self.assertEqual(s.post('/v2/transcribe', None, raw=b'x' * (MAX_BYTES + 1))[0], 413)
        self.assertEqual(s.post('/v2/transcribe', None, raw=b'')[0], 400)
        self.assertEqual(s.post('/v2/transcribe?lang=de', None, raw=b'x')[0], 400)
        self.assertEqual(s.post('/v2/transcribe', None, raw=b'x')[0], 413)      # 40 s of audio

    def test_off_is_503(self):
        s = self.serve(None, stt='off')
        self.assertEqual(s.post('/v2/transcribe', None, raw=b'x')[0], 503)

    def test_undecodable_audio_is_400(self):
        class Bad(FakeModel):
            def transcribe(self, audio, **kw):
                raise RuntimeError('invalid data')
        s = self.serve(stt(Bad()))
        s.post('/v2/transcribe', None, raw=b'x')            # first call loads the model...
        self.assertEqual(s.post('/v2/transcribe', None, raw=b'x')[0], 400)


@unittest.skipUnless(os.environ.get('ORGCS_COORD_STT_REAL') == '1', 'set ORGCS_COORD_STT_REAL=1 (needs faster_whisper + model)')
class Real(unittest.TestCase):
    def test_wav(self):
        buf = io.BytesIO()
        with wave.open(buf, 'wb') as w:
            w.setnchannels(1)
            w.setsampwidth(2)
            w.setframerate(16000)
            w.writeframes(b''.join(struct.pack('<h', int(3000 * math.sin(2 * math.pi * 440 * i / 16000))) for i in range(16000)))
        out = Stt(Config.from_env()).transcribe(buf.getvalue(), 'en')      # a tone: only the plumbing is checked
        self.assertEqual(set(out), {'text', 'lang', 'seconds', 'ms'})
        self.assertAlmostEqual(out['seconds'], 1.0, delta=.1)
