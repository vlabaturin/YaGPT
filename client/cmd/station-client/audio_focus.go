package main

import (
	"context"
	"sort"
	"sync"
	"time"
)

// In-process policy complements, but never overrides, the cross-process flock.
const (
	focusPriorityLow     = 10
	focusPriorityNotice  = 30
	focusPrioritySpotify = 40
	focusPriorityMusic   = 50
	focusPriorityVoice   = 80
	focusPriorityAlarm   = 100
)

func operationFocusPriority(op string) int {
	switch op {
	case "alarm_stop", "alarm_snooze", "alarm_resume", "listen_cancel":
		return focusPriorityAlarm
	case "say", "listen", "dialog":
		return focusPriorityVoice
	case "youtube_play", "radio_play", "soundcloud_play", "media_play", "playback_resume":
		return focusPriorityMusic
	case "spotify_start", "spotify_stop":
		return focusPrioritySpotify
	case "status", "volume_get", "volume_set", "volume_up", "volume_down", "playback_pause", "playback_stop":
		return focusPriorityLow
	default:
		return focusPriorityLow
	}
}

// Stable so jobs with equal priority keep the server order.
func sortJobsByPriority(jobs []stationJob) {
	sort.SliceStable(jobs, func(i, j int) bool {
		return operationFocusPriority(jobs[i].Operation) > operationFocusPriority(jobs[j].Operation)
	})
}

// audioFocus cancels only work owned by this daemon. The incoming owner
// reserves its place before waiting, so another reply cannot slip in before
// a due alarm. Release after closing the player and dropping the flock.
type audioFocus struct {
	mu    sync.Mutex
	owner *focusLease
}
type focusLease struct {
	priority int
	cancel   context.CancelFunc
	done     chan struct{}
}

func (f *audioFocus) take(parent context.Context, priority int) (context.Context, func(), error) {
	if err := parent.Err(); err != nil {
		return nil, nil, err
	}
	f.mu.Lock()
	old := f.owner
	if old != nil && old.priority >= priority {
		f.mu.Unlock()
		return nil, nil, errPlayerBusy
	}
	ctx, cancel := context.WithCancel(parent)
	lease := &focusLease{priority, cancel, make(chan struct{})}
	f.owner = lease
	f.mu.Unlock()
	release := sync.OnceFunc(func() {
		cancel()
		f.mu.Lock()
		if f.owner == lease {
			f.owner = nil
		}
		close(lease.done)
		f.mu.Unlock()
	})
	if old != nil {
		old.cancel()
		deadline := time.NewTimer(750 * time.Millisecond)
		defer deadline.Stop()
		select {
		case <-old.done:
		case <-deadline.C:
			release()
			return nil, nil, errPlayerBusy
		case <-ctx.Done():
			release()
			return nil, nil, ctx.Err()
		}
	}
	if ctx.Err() != nil {
		release()
		return nil, nil, ctx.Err()
	}
	return ctx, release, nil
}

func (f *audioFocus) cancelVoice() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.owner == nil || f.owner.priority != focusPriorityVoice {
		return false
	}
	f.owner.cancel()
	return true
}
