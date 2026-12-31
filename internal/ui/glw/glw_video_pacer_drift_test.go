package glw

import "testing"

func TestGlwVideoPacerDoesNotAccumulateSmallWakeLateness(t *testing.T) {
	const (
		frameInterval = int64(33333)
		wakeLateness  = int64(3000)
		start         = int64(1000000)
		epoch         = 9
		frames        = 300
	)

	p := glwVideoPacer{
		valid:      true,
		pts:        0,
		epoch:      epoch,
		releasedAt: start,
	}
	now := start
	for frame := 1; frame < frames; frame++ {
		pts := int64(frame) * frameInterval
		deadline, _, wait := glwVideoNoAudioDeadline(
			p, pts, frameInterval, epoch, now)
		if !wait {
			t.Fatalf("frame %d should wait for deadline %d", frame, deadline)
		}

		now = deadline + wakeLateness
		deadline, anchorAt, wait := glwVideoNoAudioDeadline(
			p, pts, frameInterval, epoch, now)
		if wait {
			t.Fatalf("frame %d still waiting after its deadline", frame)
		}
		p.markReleased(pts, epoch, anchorAt)
	}

	maxElapsed := int64(frames-1)*frameInterval + wakeLateness
	if elapsed := now - start; elapsed > maxElapsed {
		t.Fatalf("300 frames took %d us; want at most %d us", elapsed, maxElapsed)
	}
}

func TestGlwVideoPacerStallReanchorsWithoutBurst(t *testing.T) {
	const (
		start    = int64(1000000)
		interval = int64(33333)
		epoch    = 10
	)

	p := glwVideoPacer{
		valid:      true,
		pts:        0,
		epoch:      epoch,
		releasedAt: start,
	}
	now := start + interval + 500000
	_, anchorAt, wait := glwVideoNoAudioDeadline(
		p, interval, interval, epoch, now)
	if wait || anchorAt != now {
		t.Fatalf("stalled release anchor=%d wait=%t, want anchor=%d, no wait",
			anchorAt, wait, now)
	}

	p.markReleased(interval, epoch, anchorAt)
	deadline, anchorAt, wait := glwVideoNoAudioDeadline(
		p, 2*interval, interval, epoch, now)
	if !wait || deadline != now+interval || anchorAt != deadline {
		t.Fatalf("next frame deadline=%d anchor=%d wait=%t, want one interval later",
			deadline, anchorAt, wait)
	}
}
