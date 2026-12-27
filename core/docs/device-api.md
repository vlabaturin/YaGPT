# Station voice protocol v1

Use the paired TLS device listener and verify its server certificate. Both the device
Bearer credential and `X-Device-ID` are required. No administrator credential belongs
on the device.

- `GET /device/v1/capabilities`: protocol, turn path, default voice provider, timezone,
  input/output format and bounds. Capability support does not imply a signed-in provider.
- `POST /device/v1/stt` and admin `POST /v1/stt` return 410 `voice_disabled`.
  Standalone transcription is disabled independently of wake checks.
- `POST /device/v1/tts` and admin `POST /v1/tts` accept JSON `{"text":"..."}`
  (1–600 characters after trimming). A configured Jarvis TTS engine returns
  a WAV; disabled/unconfigured synthesis returns 503. An announcement in
  the [job queue](device-jobs.md) has a separate limit of 300 characters.
- `POST /device/v1/voice` (legacy WAV) and admin `POST /v1/voice` also
  default to **preview**. Starting after 0.22.0, clients that need Core tool
  actions must explicitly send `?execute=true`. Duplicates and invalid values
  are rejected. The Web UI WAV check always uses `?execute=false`; the
  configured provider still receives the audio.
- `POST /device/v1/turn`: raw WAV (mono PCM16 at 16 kHz, 0.1–20 seconds; max 700000
  bytes including headers). Preview by default. Only `execute=true` grants access to
  supported Core tools. The wake client requests this for an addressed question.
  Preview still sends the question to the voice provider. Optional `engine=gemini`
  selects Gemini Live, `engine=gpt` or `chatgpt` selects the browser voice bridge.
  Otherwise Core selects its configured route. No arbitrary provider/model override.
  Optional `session_id` is validated but does not guarantee retained conversation state.
- Success: `audio/wav`, `X-Request-ID`, `X-YaGPT-Intent: chat`, `X-YaGPT-Provider`,
  `X-YaGPT-Duration-Ms`. No transcript or answer text in headers. An audio reply is not
  independent confirmation of a hardware action.
- Optional content negotiation: with `Accept: application/vnd.yagpt.pcm16-stream` and a
  Gemini Live reply, the response has that content type and carries little-endian uint32
  byte counts followed by mono s16le 16 kHz PCM frames; a zero-length frame marks success.
  EOF alone is failure, and after the first frame there is no JSON error sentinel. Other
  engines and older servers still answer with `audio/wav`; clients must not replay a failed
  turn on the other path.
- `POST /device/v1/turn-stream` is preview-only (omit `execute` or use `false`).
  For Gemini Live it emits incremental SSE `audio` events (self-contained 16 kHz WAV
  chunks, first ~3.2 KiB then ~8 KiB, at most 16) as audio arrives, then `completed`
  with the chunk count; other engines send one full WAV chunk. An error after the first
  frame closes with `error` and `chunks`, not an HTTP status. This is still preview-only
  and not duplex.
- `POST /device/v1/turn/prepare`: optional pre-warm of one TLS socket for the next Gemini
  question when the server advertises `gemini_preconnect` (env `YAGPT_GEMINI_PRECONNECT=1`).
  It sends no HTTP request, API key or WebSocket upgrade; the socket expires unused. The
  regular turn path is unchanged when the flag is off.
- Do not automatically replay turns: after a network interruption, timeout or synthesis
  failure a command may already be committed. Within one Gemini exchange, duplicate calls
  are answered from the first result and the audio is not retried after invoking a tool.
  `X-Request-ID` is a correlation ID, not an idempotency key across requests.
- Admin device status exposes `turns_started` (admitted, including malformed audio),
  `turns_completed` (successful response), `last_turn_ms`, `last_first_audio_ms`,
  `streamed_turns`, and the last telemetry snapshot.

## Internal primary-client helpers

These short-audio endpoints are not general-purpose or secondary-device APIs. They accept
mono PCM16 16 kHz WAV up to 400 KiB and use the same paired device TLS authentication.

- `POST /device/v1/wake-check`: returns `kind` (empty for no match, or `gemini`, `gpt`,
  `stop`, `snooze`, `resume`, `cancel`) and `text`. The current Vosk helper returns a
  canonical phrase instead of the question. TFLite returns an empty text plus score,
  threshold, class and, when available for a detected name, `has_question`. The client
  with an on-device model does not use this endpoint. Since 0.9.0, the client adds
  `?mode=idle` (prefer the opening name over a later command) or `?mode=ring`
  (only stop/snooze). Omit the parameter for legacy peak selection; invalid or repeated
  values return HTTP 400. Update the server-side TFLite helper as well as Core.
- `POST /device/v1/speech-check`: returns a short private transcript (`text`, up to
  300 Unicode characters) to filter a separate question after a wake word. Do not log it.
  The local verifier is not the cloud voice provider.
- The heartbeat response advertises `wake_diagnostics: true` and may include `log_level`.
  Clients wait for that capability before sending `wake_listener` / `wake_event` to avoid
  breaking strict legacy servers. See [logging](logging.md) for the codes.
- Heartbeat also advertises `voice_timing: true` (the client may use the PCM stream and
  report `wake_first_pcm_ms`, `speaking`, `interrupted`) and `gemini_preconnect`.
- Device alarm pause/resume calls may include the exact `due_at` occurrence; when
  present it is validated (409 if stale), while legacy requests without it keep the
  previous behavior. Device credentials still cannot delete alarms; the station
  cancels its own timer through an occurrence-bound `/v1/commands` request.
