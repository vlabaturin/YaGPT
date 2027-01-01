package main

import (
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// A confirmed command is written as an occurrence receipt, not just
// "stop": the active cache may change before the scheduler consumes it.
func validControlOccurrence(a scheduledAlarm) bool {
	if len(a.ID) != 32 || strings.Trim(a.ID, "0123456789abcdef") != "" {
		return false
	}
	due, e := time.Parse(time.RFC3339Nano, a.DueAt)
	return e == nil && !due.IsZero() && !a.Played && !a.Acknowledged && (a.Kind == "timer" || a.Kind == "alarm")
}

func singleStopTarget(cache alarmCache, kind string) (scheduledAlarm, bool) {
	var target scheduledAlarm
	for _, a := range cache.Alarms {
		if a.Kind != kind || a.Played || a.Acknowledged {
			continue
		}
		if target.ID != "" || !validControlOccurrence(a) {
			return scheduledAlarm{}, false
		}
		target = a
	}
	return target, target.ID != ""
}

func namedStopReceipt(cache alarmCache, kind string) string {
	a, ok := singleStopTarget(cache, kind)
	if !ok {
		return ""
	}
	return "cancel " + kind + " " + a.ID + " " + a.DueAt + " " + strconv.FormatInt(time.Now().UnixMilli(), 10)
}

func resolveNamedStop(cache alarmCache, s string) (scheduledAlarm, bool) {
	f := strings.Fields(s)
	if len(f) != 5 || f[0] != "cancel" {
		return scheduledAlarm{}, false
	}
	ms, err := strconv.ParseInt(f[4], 10, 64)
	age := time.Since(time.UnixMilli(ms))
	if err != nil || age < 0 || age > 5*time.Second {
		return scheduledAlarm{}, false
	}
	a, ok := singleStopTarget(cache, f[1])
	return a, ok && a.ID == f[2] && a.DueAt == f[3]
}

// Only permit the helper's exact, independently verified control vocabulary.
// The local classifier never supplies text and cannot authorize deletion.
func (m wakeMatch) namedTarget() string {
	if m.Kind != "gemini" && m.Kind != "gpt" {
		return ""
	}
	switch m.Text {
	case m.Kind + " стоп таймер":
		return "timer"
	case m.Kind + " стоп будильник":
		return "alarm"
	}
	return ""
}

func (c *client) queueNamedStop(kind string) error {
	dir := c.cfg.StateDir
	receipt := namedStopReceipt(loadCache(filepath.Join(dir, "alarms-cache.json")), kind)
	if receipt == "" || alarmActive(dir) {
		c.wake.event("filtered")
		logInfof("wake: no unique idle %s occurrence", kind)
		return nil
	}
	if e := atomicWrite(filepath.Join(dir, "alarm-command"), []byte(receipt+"\n")); e != nil {
		return e
	}
	c.wake.event("command")
	logInfof("wake: explicit %s cancellation queued", kind)
	return nil
}
