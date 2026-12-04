# Vendored from multi_agent_ugv/ugv_ws/src/ugv_coordinator/ugv_coordinator/lang.py, copied 2026-11-30.
# Modifications: none to logic; only the package name in the (relative) imports is unchanged. No ROS dependency.
"""Operator language per turn: 'ko', 'vi' or 'en'. Hangul means Korean; Vietnamese letters (đ, ơ, ư, tone marks) decide at once; text typed
without accents counts as Vietnamese with two or more common Vietnamese words that are not English words. Anything
else that has letters is English; text without either (e.g. 'ok', '?') keeps the previous language."""
import re

HANGUL = re.compile('[\uac00-\ud7a3\u3131-\u318e]')
VI_CHARS = re.compile('[àáảãạăằắẳẵặâầấẩẫậèéẻẽẹêềếểễệìíỉĩịòóỏõọôồốổỗộơờớởỡợùúủũụưừứửữựỳýỷỹỵđ]', re.I)
VI_WORDS = {'tim', 'xe', 'mau', 'di', 'dung', 'lai', 'kham', 'pha', 'ban', 'gi', 'khong', 'toi', 'minh', 'xanh',
            'den', 'trang', 'vang', 'nguoi', 'dap', 'tai', 'cach', 'bao', 'xa', 'nhieu', 'nay', 'kia', 'cho', 'oi',
            'nhe', 've', 'khu', 'vuc', 'xung', 'quanh', 'thay', 'chao', 'ban', 'duoc', 'roi', 'chua', 'dau', 'hay',
            'phia', 'truoc', 'sau', 'trai', 'phai', 'tho', 'cam', 'xam', 'nau', 'thoi', 'luon', 'giup', 'lam'}
EN_WORDS = {'ok', 'okay', 'yes', 'no', 'hi', 'hello'}           # too short / shared to decide alone


def detect(text, prev='en'):
    if HANGUL.search(text):
        return 'ko'
    if VI_CHARS.search(text):
        return 'vi'
    words = re.findall(r'[a-z]+', text.lower())
    if sum(w in VI_WORDS for w in words) >= 2:
        return 'vi'
    if any(w not in EN_WORDS for w in words):
        return 'en'
    return prev
