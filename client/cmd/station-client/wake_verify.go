package main

import "yagpt-client/internal/spotter"

// Each decision needs evidence from the whole opening word, not just
// a high streaming peak in the middle of a sentence. A strong independent
// verifier can recover a quiet name missed by the streaming model.
func verifiedName(heard string, name spotter.Evidence) string {
	if name.Kind != "gemini" && name.Kind != "gpt" {
		return ""
	}
	if name.Kind == heard && name.Score >= .32 || heard == "" && name.Score >= .69 {
		return name.Kind
	}
	return ""
}

func verifiedControl(primary spotter.Result, cmd spotter.Evidence) string {
	if cmd.Kind != "stop" && cmd.Kind != "snooze" && cmd.Kind != "resume" {
		return ""
	}
	if primary.Kind == cmd.Kind && (cmd.Score >= .48 || primary.Score >= .95 && cmd.Score >= .24) ||
		cmd.Score >= .93 && primary.Kind == "" {
		return cmd.Kind
	}
	return ""
}

func (s *wakeSegment) classifyLocal(heard string, afterName int, primary spotter.Result, ring bool) (string, bool) {
	var w spotter.Window
	samples := s.pcm
	if ring && len(samples) > 140*wakeBlockOut {
		// A tone can span an entire recording. Let a new command at the
		// tail interrupt it, but never move the name window in idle mode.
		samples = samples[len(samples)-140*wakeBlockOut:]
	}
	if !w.Prepare(samples) {
		return "", false
	}
	if ring {
		return verifiedControl(primary, w.Command()), false
	}
	name := w.Name()
	span := len(s.pcm)/wakeBlockOut - s.count - s.quiet
	if chosen := verifiedName(heard, name); chosen != "" {
		// A slow "джи-пи-ти" can have >200 ms left after an early peak.
		// Require independent continuation evidence or a full phrase.
		more := span >= 130 || (span >= 82 && name.Joined >= .65) || (afterName >= 42 && span >= 108)
		return chosen, more
	}
	// Never reinterpret a rejected name as control of an unrelated timer.
	if heard != "" || span > 130 || primary.Kind == "stop" {
		return "", false
	}
	cmd := w.Command()
	if !s.shortCommand() && (cmd.Score < .88 || span >= 106 || name.Score >= .2) {
		return "", false
	}
	return verifiedControl(primary, cmd), false
}
