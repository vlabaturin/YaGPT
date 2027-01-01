#!/usr/bin/env python3
"""Offline tests of the two-decoder command fast path."""
import importlib.util
from pathlib import Path
import unittest
from unittest.mock import patch

spec = importlib.util.spec_from_file_location("wake_asr", Path(__file__).with_name("wake-asr.py"))
wake = importlib.util.module_from_spec(spec)
spec.loader.exec_module(wake)


class AddressedStop(unittest.TestCase):
    def test_require_named_target(self):
        for v, w, expected in (
                ("гемини стоп таймер", "Гемини, стоп таймер!", "gemini стоп таймер"),
                ("джи пи ти удали будильник", "Джи-пи-ти, отключи будильник", "gpt стоп будильник"),
                ("стоп таймер", "Gemini убери таймер", "gemini стоп таймер"),
                ("стоп", "Джемини стоп", "cancel"),
                ("", "ChatGPT stop", "cancel")):
            self.assertEqual(wake.verified_phrase(v, w), expected)

    def test_ring_target(self):
        for v, w, expected in (("стоп", "Стоп!", "стоп"), ("стоп", "Стоп таймер!", "стоп таймер"),
                               ("стоп будильник", "Останови таймер", ""), ("стоп", "Стопка", "")):
            with patch.object(wake, "_whisper_text", return_value=w):
                self.assertEqual(wake.classify(v, bytes(16000), ringing=True), expected)

    def test_no_unsafe_shortcuts(self):
        for w in ("не говори гемини стоп таймер", "гемини не удаляй таймер", "гемини стопка таймер",
                  "стоп таймер", "гемини стоп таймер на кухне", "гемини стоп таймер 2",
                  "гемини стоп таймер и будильник", "Гемини, что значит стоп таймер?"):
            self.assertNotEqual(wake.verified_phrase("гемини стоп таймер", w), "gemini стоп таймер")
        for v in ("гемини", "гемини стоп будильник", "пауза таймер", "джи пи ти стоп таймер"):
            self.assertNotEqual(wake.verified_phrase(v, "Гемини убери таймер"), "gemini стоп таймер")


if __name__ == "__main__":
    unittest.main()
