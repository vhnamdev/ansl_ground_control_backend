# Sealed test set: team_test_v1.jsonl

- Created: 2026-11-30, 182 hand-written rows (vi 64, en 63, ko 55), each `{id, lang, text, kind, acts, slots}`.
- sha256: `1a04354a0a7b87686bfe33fb1c759667b78bae7fe23f85ac1d11f43a9f931770`
- Written BEFORE the generator, templates or any model existed, and not looked at while writing them.
- Rule: never used for training, template writing or threshold choice. Evaluated once, at the end (`evaluate_sealed.py`).
  The generator drops any row whose normalised text equals a sealed row. If the set is edited or the system is
  retuned after seeing its results, say so in REPORT and mark the set as no longer sealed (new hash).
- Slot convention: ROBOT = id only; ROLE = role word only; TYPE = vehicle type phrase; TEAM = whole-team phrase;
  TARGET = target noun or id; AREA = area phrase; LAT/LON = the numerals. Korean particles are not part of a span.
  Negated entities ("đừng gửi xe") are not tagged.
- Evaluation fixture (evaluate_sealed.py): team uav-001 (uav, scout), ugv-001 (ugv, supply), qd-001 (quadruped,
  approach); detection victim-1 (person); one drawn area. Gold plan = the assembler run on the gold labels.
