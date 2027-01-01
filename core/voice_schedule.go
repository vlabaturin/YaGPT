package main

import (
	"context"
	"strings"
)

// Do not enqueue an unscoped "stop" which could reach another timer long
// after the user spoke. Resolve once, then compare the occurrence under lock.
func (s *core) controlVoiceSchedule(ctx context.Context, args map[string]any) map[string]any {
	failure := func(code string) map[string]any { return map[string]any{"ok": false, "error": code} }
	kind := voiceArgString(args, "target")
	if kind != "alarm" && kind != "timer" {
		return failure("explicit_target_required")
	}
	action := strings.ToLower(voiceArgString(args, "action"))
	switch action {
	case "pause", "snooze", "отложить":
		action = "pause"
		if kind == "alarm" {
			action = "snooze"
		}
	case "resume", "продолжи":
		if kind != "timer" {
			return failure("invalid_alarm_action")
		}
		action = "resume"
	case "stop", "стоп":
		action = "stop"
	default:
		return failure("invalid_alarm_action")
	}
	label := ""
	if raw, ok := args["label"]; ok {
		v, ok := raw.(string)
		if !ok || !textOK(v, 120) {
			return failure("invalid_label")
		}
		label = normalizeCommand(v)
		if label == "" {
			return failure("invalid_label")
		}
	}
	rows := s.alarms.voiceActive(kind, label, action == "snooze")
	var target *alarm
	for i := range rows {
		a := &rows[i]
		if action == "pause" && a.Paused || action == "resume" && !a.Paused {
			continue
		}
		if target != nil {
			return failure("ambiguous_target")
		}
		target = a
	}
	if target == nil {
		return failure("no_matching_occurrence")
	}
	if ctx.Err() != nil {
		return failure("cancelled")
	}
	var problem *alarmProblem
	if action == "stop" {
		problem = s.alarms.voiceCancel(*target)
	} else {
		_, problem = s.alarms.change(target.ID, action, &target.DueAt, 300)
	}
	if problem != nil {
		return failure(problem.code)
	}
	return map[string]any{"ok": true, "action": action, "target": kind, "status": "applied"}
}
