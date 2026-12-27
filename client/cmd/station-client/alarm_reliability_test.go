package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

func TestSchedulerSnoozeDoesNotReplayStaleOccurrence(t *testing.T) {
	a := testAlarm("morning", time.Now())
	stale := make(chan struct{})
	played := make(chan occurrence, 4)
	var fetches, acks atomic.Int32
	io := alarmIO{now: time.Now, retry: time.Second,
		fetch: func(ctx context.Context) ([]scheduledAlarm, error) {
			if fetches.Add(1) == 1 {
				select {
				case <-stale:
				case <-ctx.Done():
					return nil, ctx.Err()
				}
			}
			return []scheduledAlarm{a}, nil
		},
		play: func(ctx context.Context, row scheduledAlarm) error {
			select {
			case played <- row.key():
			case <-ctx.Done():
				return ctx.Err()
			}
			return errAlarmSnoozed
		},
		ack:  func(context.Context, scheduledAlarm) error { acks.Add(1); return nil },
		save: func(alarmCache) error { return nil }}
	stop := startAlarmTest(t, alarmCache{[]scheduledAlarm{a}}, 20*time.Millisecond, io)
	waitAlarm(t, played)
	close(stale)
	select {
	case <-played:
		t.Error("snoozed occurrence immediately replayed")
	case <-time.After(100 * time.Millisecond):
	}
	stop()
	if acks.Load() != 0 {
		t.Fatal("snooze must not ACK")
	}
}

func TestSchedulerExpiredTimerBackoff(t *testing.T) {
	a := testAlarm("old", time.Now().Add(-time.Minute))
	a.Kind = "timer"
	var attempts, plays atomic.Int32
	started := make(chan struct{}, 1)
	io := alarmIO{now: time.Now, retry: time.Second,
		fetch: func(ctx context.Context) ([]scheduledAlarm, error) { <-ctx.Done(); return nil, ctx.Err() },
		play:  func(context.Context, scheduledAlarm) error { plays.Add(1); return nil },
		ack: func(context.Context, scheduledAlarm) error {
			if attempts.Add(1) == 1 {
				started <- struct{}{}
			}
			return errors.New("offline")
		},
		save: func(alarmCache) error { return nil }}
	stop := startAlarmTest(t, alarmCache{[]scheduledAlarm{a}}, time.Second, io)
	waitAlarm(t, started)
	time.Sleep(40 * time.Millisecond)
	stop()
	if attempts.Load() != 1 || plays.Load() != 0 {
		t.Fatalf("expired timer ACK attempts=%d playback=%d", attempts.Load(), plays.Load())
	}
}

func TestSchedulerBlockedPauseDoesNotDelayAlarm(t *testing.T) {
	a := testAlarm("morning", time.Now().Add(60*time.Millisecond))
	timer := testAlarm("tea", time.Now().Add(time.Hour))
	timer.Kind = "timer"
	cmd := filepath.Join(t.TempDir(), "alarm-command")
	if err := os.WriteFile(cmd, []byte("pause"), 0600); err != nil {
		t.Fatal(err)
	}
	paused := make(chan struct{}, 1)
	played := make(chan string, 1)
	io := alarmIO{now: time.Now, retry: time.Second, commandPath: cmd,
		fetch: func(ctx context.Context) ([]scheduledAlarm, error) { <-ctx.Done(); return nil, ctx.Err() },
		pause: func(ctx context.Context, row scheduledAlarm) error {
			if row.ID != "tea" {
				t.Errorf("wrong timer: %s", row.ID)
			}
			paused <- struct{}{}
			<-ctx.Done()
			return ctx.Err()
		},
		play: func(ctx context.Context, row scheduledAlarm) error { played <- row.ID; <-ctx.Done(); return ctx.Err() },
		save: func(alarmCache) error { return nil }}
	startAlarmTest(t, alarmCache{[]scheduledAlarm{a, timer}}, time.Hour, io)
	waitAlarm(t, paused)
	select {
	case id := <-played:
		if id != "morning" {
			t.Errorf("wrong alarm: %s", id)
		}
	case <-time.After(450 * time.Millisecond):
		t.Fatal("pause HTTP delayed local alarm")
	}
}

func TestSchedulerFailedWarningBackoff(t *testing.T) {
	a := testAlarm("soon", time.Now().Add(5*time.Second))
	a.Kind = "timer"
	var n atomic.Int32
	started := make(chan struct{}, 1)
	io := alarmIO{now: time.Now, retry: time.Second,
		fetch: func(ctx context.Context) ([]scheduledAlarm, error) { <-ctx.Done(); return nil, ctx.Err() },
		warn: func(context.Context, scheduledAlarm) error {
			if n.Add(1) == 1 {
				started <- struct{}{}
			}
			return errors.New("busy")
		},
		save: func(alarmCache) error { return nil }}
	stop := startAlarmTest(t, alarmCache{[]scheduledAlarm{a}}, time.Second, io)
	waitAlarm(t, started)
	time.Sleep(40 * time.Millisecond)
	stop()
	if n.Load() != 1 {
		t.Fatalf("warning busy loop: %d attempts", n.Load())
	}
}
