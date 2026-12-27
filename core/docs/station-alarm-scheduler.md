# Station alarm scheduler
The device service keeps its existing invocation: `serve --alarms --interval 5s`.
Heartbeat and alarm snapshots run independently. Once a future occurrence has
reached the device, a local timer wakes at its own deadline, not at the next
heartbeat. The audible start is not hard real time: scheduling, native audio
ownership, and the station's wall clock still matter. ACK follows the end of
the sound, not its start. New server-side timers are not visible until fetched.

* The last successful snapshot is retained offline; failed or oversized
  snapshots don't mean “cancel all.” A successful empty snapshot does.
* A previously cached alarm may sound up to 30 minutes late; older unplayed
  entries do not ring. An occurrence canceled on the server while the station
  is offline cannot be distinguished from a valid one until the next sync.
* The scheduler never starts playback if an assistant request owns the audio
  lock or native PCM is busy. It retries after one second; it does not stop
  native services. Concurrent alarms play sequentially. A reconciled deletion
  or snooze cancels an active playback for the superseded occurrence.
* Occurrence identity is the device-scoped ID plus the exact server due_at
  string. Played status is written privately via temp file, file fsync, rename
  and directory fsync before ACK. Failed ACKs retry without replaying on
  restart. If local persistence fails the instance retains the played marker
  and retries without ACK. A second local process cannot own the scheduler.
* A power cut between physical playback and durable recording of the result can
  cause a repeat on reboot; audio output and filesystem writes cannot form
  one atomic transaction. Updates/deletions cannot be guaranteed offline.
* Alarm playback takes in-process audio focus above voice. A due alarm cancels
  only a YaGPT-owned voice reply (waiting up to 750 ms for its lock to close)
  and never touches native Quasar/Alice processes. A ringing alarm cannot be
  replaced by another voice turn. A command file is polled every 80 ms, so
  "stop" or "snooze" interrupts the current tone rather than the gap after it.
  External cancellation (shutdown or a superseding snapshot) is not ACKed.
* The local scheduler records `snooze_until` before Core confirms a snooze; it
  survives a restart and is cleared when a valid response arrives. A snooze
  response must keep the same ID/kind and move `due_at` strictly forward.
  Pause/resume requests carry the exact `due_at`; stale occurrences are
  rejected. Device tokens cannot DELETE alarms, so a timer cancellation is sent
  through an occurrence-bound `/v1/commands` request and must report
  `timer_cancel` executed.
* Failed sends and expired rows back off instead of replaying a stale occurrence.
  A blocked pause does not delay an alarm. Category volumes are read from
  `volumes.json`, falling back to the verified `volumes.last-good.json` copy;
  speech uses sub-percent gain and never falls back to full volume on a
  malformed file.
* No alarms, text, or audio are sent to a new endpoint. Synthetic tests run
  with fake playback and network; no physical station or real alarm is needed:
  `go test -race ./cmd/station-client`.
