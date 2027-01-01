package core

import (
	"testing"

	mediacore "github.com/czz/movian-go/internal/media/core"
)

func TestSLESFlushDiscardsOldMarks(t *testing.T) {
	var marks slesMarks
	marks.clear()
	marks.put(1, 24000000, 1)
	marks.selectSlot(1, 1000)
	marks.put(2, 24100000, 1)

	marks.clear()
	mp := &mediacore.MediaPipe{AudioClock: 30000000, AudioClockEpoch: 2, AudioClockAvtime: 50000000}
	marks.apply(mp, 200000, 51000000)
	marks.selectSlot(2, 2000)
	marks.apply(mp, 200000, 52000000)
	if mp.AudioClock != 30000000 || mp.AudioClockEpoch != 2 || mp.AudioClockAvtime != 50000000 {
		t.Fatalf("old mark changed the new clock: clock=%d epoch=%d avtime=%d", mp.AudioClock, mp.AudioClockEpoch, mp.AudioClockAvtime)
	}

	marks.put(3, 31000000, 2)
	marks.selectSlot(3, 3000)
	marks.apply(mp, 200000, 53000000)
	if mp.AudioClock != 30800000 || mp.AudioClockEpoch != 2 || mp.AudioClockAvtime != 53000000 {
		t.Fatalf("new mark not applied: clock=%d epoch=%d avtime=%d", mp.AudioClock, mp.AudioClockEpoch, mp.AudioClockAvtime)
	}
}

func TestSLESMarkedClockAfterUnderrun(t *testing.T) {
	clock, delta := slesMarkedClock(49953744, 200000, 60000000, 10000000, false)
	if clock != 49753744 || delta != 10246256 {
		t.Fatalf("same-epoch mark after underrun: clock=%d delta=%d", clock, delta)
	}
	clock, delta = slesMarkedClock(10000000, 200000, 20000000, 10195000, false)
	if clock != 9800000 || delta != 10197000 {
		t.Fatalf("ordinary jitter: clock=%d delta=%d", clock, delta)
	}
	clock, delta = slesMarkedClock(10000000, 200000, 20000000, 10195000, true)
	if clock != 9800000 || delta != 10200000 {
		t.Fatalf("new epoch: clock=%d delta=%d", clock, delta)
	}
}

// Without a player, early wakeups must not use up sound faster than it plays.
func TestSlesPacerHoldsThePace(t *testing.T) {
	const tile = int64(21333) // 1024 samples at 48 kHz
	var p slesPacer
	used := 0
	for now := int64(5000000); now < 6000000; now += 1000 { // woken by enqueues
		due, sleep := p.take(now, tile)
		if due {
			used++
		}
		if sleep < 1 || sleep > 22 {
			t.Fatalf("sleep %d ms at %d", sleep, now)
		}
	}
	if used != 47 { // the first at once, then one every 21.333 ms
		t.Fatalf("%d tiles used in 1 s, want 47", used)
	}
	first, _ := p.take(9000000, tile) // after a pause
	second, _ := p.take(9001000, tile)
	if !first || second {
		t.Fatalf("after a gap: first=%v second=%v, want one tile, no burst", first, second)
	}
}

// A player that comes back after an outage resumes the clock. The outage was
// not a pause: the sound was used up and the picture went on.
func TestSlesClockAfterOutage(t *testing.T) {
	const second = int64(1000000)
	mp := &mediacore.MediaPipe{}
	mp.AudioClock, mp.AudioClockAvtime, mp.AudioClockEpoch = second, second, 1
	p := audioPause{priming: true}
	p.stall(2 * second) // the reconfigure that failed

	slesDiscardClock(mp, 11*second, 0, 1, 12*second) // the last sound used up
	p.resume(mp, 12*second+100000)                   // the new player is primed

	clock := mp.AudioClock + (12*second + 100000) - mp.AudioClockAvtime
	if clock < 11*second || clock > 11*second+200000 {
		t.Fatalf("clock %d after the outage, want about %d", clock, 11*second)
	}
}

// A rebuilt player counts its position from 0. With the old player's sample
// count left over, the clock stood for as long as had already been played.
func TestSlesClockAfterPlayerRebuild(t *testing.T) {
	const second, rate, tile = int64(1000000), 48000, 1024
	s := fullSles()
	s.samplesSent = 16 * rate // 16 s played
	s.dropPlayer(func(string) {})
	s.player = "next player"

	var marks slesMarks
	marks.clear()
	marks.put(1, 20*second, 1)
	marks.selectSlot(1, s.samplesSent)
	s.samplesSent += tile // the first sound; position still 0

	mp := &mediacore.MediaPipe{AudioClock: 19 * second, AudioClockEpoch: 1}
	marks.apply(mp, slesDelay(s.samplesSent, 0, rate, tile), 30*second)

	if mp.AudioClock < 19*second+second/2 || mp.AudioClock > 20*second {
		t.Fatalf("clock %d at the first sound of the new player, want about %d",
			mp.AudioClock, 20*second)
	}
}
