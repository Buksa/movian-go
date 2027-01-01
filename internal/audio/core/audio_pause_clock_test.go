package core

import (
	"testing"

	mediacore "github.com/czz/movian-go/internal/media/core"
)

func TestAudioResumeClockAvtime(t *testing.T) {
	for _, tt := range []struct {
		name                      string
		anchor, paused, now, want int64
	}{
		{"seven second pause", 10000000, 11000000, 18000000, 17000000},
		{"mark during pause", 14000000, 11000000, 18000000, 18000000},
		{"no anchor", 0, 11000000, 18000000, 0},
		{"not paused", 10000000, 0, 18000000, 10000000},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := audioResumeClockAvtime(tt.anchor, tt.paused, tt.now); got != tt.want {
				t.Fatalf("anchor=%d, want %d", got, tt.want)
			}
		})
	}
}

// Times are in microseconds. The anchor is what video extrapolates from.
func TestAudioPauseClock(t *testing.T) {
	const s = int64(1000000)
	newPipe := func() *mediacore.MediaPipe { return &mediacore.MediaPipe{AudioClockAvtime: 10 * s} }

	t.Run("pause while priming, no more audio", func(t *testing.T) {
		mp, p := newPipe(), &audioPause{priming: true}
		p.pause(11 * s)
		if p.play(mp, 16*s) {
			t.Fatal("player started before the ring refilled")
		}
		if mp.AudioClockAvtime != 15*s || mp.RealtimeDelta != 5*s {
			t.Fatalf("anchor=%d delta=%d, want the 5 s pause removed", mp.AudioClockAvtime, mp.RealtimeDelta)
		}
	})

	t.Run("pause after a flush that got no refill", func(t *testing.T) {
		mp, p := newPipe(), &audioPause{priming: true}
		p.stall(10 * s)
		p.pause(30 * s) // video ran for 20 s on the clock
		p.play(mp, 35*s)
		if mp.AudioClockAvtime != 15*s {
			t.Fatalf("anchor=%d, want only the pause removed", mp.AudioClockAvtime)
		}
	})

	// A flush at 11 s, Pause, Play at 16 s, and the ring fills only at 20 s.
	playThenRefill := func(t *testing.T, newEpochAt, want int64) {
		mp, p := newPipe(), &audioPause{priming: true}
		p.stall(11 * s)
		p.pause(11 * s)
		p.play(mp, 16*s)
		if newEpochAt != 0 { // the first tile of a new epoch sets the anchor
			mp.AudioClockAvtime = newEpochAt
		}
		p.priming = false
		p.resume(mp, 20*s)
		if mp.AudioClockAvtime != want {
			t.Fatalf("anchor=%d, want %d", mp.AudioClockAvtime, want)
		}
	}
	t.Run("play then late refill", func(t *testing.T) { playThenRefill(t, 0, 19*s) })
	t.Run("play then late refill, new epoch", func(t *testing.T) { playThenRefill(t, 18*s, 20*s) })

	t.Run("play, no refill, pause, play", func(t *testing.T) {
		mp, p := newPipe(), &audioPause{priming: true}
		p.pause(11 * s)
		p.play(mp, 16*s)
		p.pause(30 * s) // video ran for 14 s on the clock
		p.play(mp, 35*s)
		if mp.AudioClockAvtime != 20*s || mp.RealtimeDelta != 10*s {
			t.Fatalf("anchor=%d delta=%d, want the two 5 s pauses removed", mp.AudioClockAvtime, mp.RealtimeDelta)
		}
	})

	t.Run("play without a pause", func(t *testing.T) {
		mp, p := newPipe(), &audioPause{priming: true}
		p.stall(11 * s)
		p.play(mp, 12*s)
		if mp.AudioClockAvtime != 10*s {
			t.Fatalf("anchor=%d, want unchanged", mp.AudioClockAvtime)
		}
		p.priming = false
		p.resume(mp, 13*s)
		if mp.AudioClockAvtime != 12*s {
			t.Fatalf("anchor=%d, want the 2 s refill removed", mp.AudioClockAvtime)
		}
	})
}
