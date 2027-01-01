package glw

import (
	"testing"

	mediacore "github.com/czz/movian-go/internal/media/core"
)

func TestAndroidPacingFarFromAudio(t *testing.T) {
	p := glwVideoPacer{valid: true, pts: 57000000, epoch: 1, releasedAt: 1000000}
	deadline, _, wait, pacing := glwVideoAndroidDeadline(p, 57040000, 40000, 1, 63040000, 1, 1000000)
	if !wait || !pacing || deadline != 1020000 {
		t.Fatalf("late frame: deadline=%d wait=%t pacing=%t", deadline, wait, pacing)
	}
	deadline, _, wait, pacing = glwVideoAndroidDeadline(p, 69000000, 40000, 1, 63000000, 1, 1000000)
	if !wait || pacing || deadline != 7000000 {
		t.Fatalf("early frame: deadline=%d wait=%t pacing=%t", deadline, wait, pacing)
	}
	deadline, _, wait, pacing = glwVideoAndroidDeadline(p, 57040000, 40000, 2, 63040000, 1, 1000000)
	if wait || !pacing || deadline != 1000000 {
		t.Fatalf("new epoch: deadline=%d wait=%t pacing=%t", deadline, wait, pacing)
	}
}

// The loop mirrors surfaceDeliver: the pacer is reset while audio leads, and a
// paced frame becomes the anchor for the next one.
func TestAndroidPacingAudioLeadCeiling(t *testing.T) {
	const s, frame = int64(1000000), int64(40000)
	const clock = 100 * s

	_, _, wait, pacing := glwVideoAndroidDeadline(glwVideoPacer{}, clock+glwVideoMaxAudioLead, frame, 1, clock, 1, s)
	if !wait || pacing {
		t.Fatalf("at the limit: wait=%t pacing=%t, want to wait for audio", wait, pacing)
	}
	_, _, wait, pacing = glwVideoAndroidDeadline(glwVideoPacer{}, clock+glwVideoMaxAudioLead+1, frame, 1, clock, 1, s)
	if wait || !pacing {
		t.Fatalf("over the limit: wait=%t pacing=%t, want no-audio pacing", wait, pacing)
	}

	var p glwVideoPacer
	now, duration := s, frame
	release := func(pts int64) (waited int64) {
		start := now
		for range 10 {
			deadline, anchor, wait, pacing := glwVideoAndroidDeadline(p, pts, duration, 1, clock+now-s, 1, now)
			if !pacing {
				p = glwVideoPacer{}
			}
			if wait {
				now = deadline
				continue
			}
			if pacing {
				p.markReleased(pts, 1, anchor)
			}
			return now - start
		}
		t.Fatalf("frame %d never released", pts)
		return 0
	}

	// One corrupt frame, then normal ones slightly ahead of audio.
	release(clock + 1000*s)
	for i := int64(1); i <= 3; i++ {
		pts := clock + i*frame
		if release(pts); clock+now-s != pts {
			t.Fatalf("frame %d after a corrupt one released at clock %d, want %d", i, clock+now-s, pts)
		}
	}
	// The same when the normal frames are late: catch up at 2x, also without
	// frame durations (HLS TS).
	for _, duration = range []int64{frame, 0} {
		release(clock + 1000*s)
		release(clock - s)
		for i := int64(1); i <= 3; i++ {
			if got := release(clock - s + i*frame); got != frame/2 {
				t.Fatalf("duration %d: late frame %d waited %d, want %d", duration, i, got, frame/2)
			}
		}
	}
	duration = frame

	// A whole run over the limit plays at its own frame rate.
	release(clock + 2000*s)
	for i := int64(1); i <= 3; i++ {
		if got := release(clock + 2000*s + i*frame); got != frame {
			t.Fatalf("over-limit frame %d waited %d, want %d", i, got, frame)
		}
	}
}

func TestGlwVideoNoAudioDeadline(t *testing.T) {
	prev := glwVideoPacer{
		valid:      true,
		pts:        1000000,
		epoch:      4,
		releasedAt: 5000000,
	}

	tests := []struct {
		name                     string
		pacer                    glwVideoPacer
		pts, duration            int64
		epoch                    int
		now                      int64
		wantDeadline, wantAnchor int64
		wantWait                 bool
	}{
		{
			name:         "steady 30 fps",
			pacer:        prev,
			pts:          1033333,
			duration:     33333,
			epoch:        4,
			now:          5000000,
			wantDeadline: 5033333,
			wantAnchor:   5033333,
			wantWait:     true,
		},
		{
			name:         "PTS jump falls back to duration",
			pacer:        prev,
			pts:          7000001,
			duration:     40000,
			epoch:        4,
			now:          5000000,
			wantDeadline: 5040000,
			wantAnchor:   5040000,
			wantWait:     true,
		},
		{
			name:         "PTS gap 3s is kept",
			pacer:        prev,
			pts:          4000000,
			duration:     100000,
			epoch:        4,
			now:          5000000,
			wantDeadline: 8000000,
			wantAnchor:   8000000,
			wantWait:     true,
		},
		{
			name:         "PTS gap over 5s uses duration",
			pacer:        prev,
			pts:          7000001,
			duration:     100000,
			epoch:        4,
			now:          5000000,
			wantDeadline: 5100000,
			wantAnchor:   5100000,
			wantWait:     true,
		},
		{
			name:         "overlong duration is capped",
			pacer:        prev,
			pts:          mediacore.PTSUnset,
			duration:     10000000,
			epoch:        4,
			now:          5000000,
			wantDeadline: 10000000,
			wantAnchor:   10000000,
			wantWait:     true,
		},
		{
			name:         "PTS interval works without duration",
			pacer:        prev,
			pts:          1033333,
			epoch:        4,
			now:          5000000,
			wantDeadline: 5033333,
			wantAnchor:   5033333,
			wantWait:     true,
		},
		{
			name:         "missing PTS falls back to duration",
			pacer:        prev,
			pts:          mediacore.PTSUnset,
			duration:     33333,
			epoch:        4,
			now:          5000000,
			wantDeadline: 5033333,
			wantAnchor:   5033333,
			wantWait:     true,
		},
		{
			name:         "missing PTS and duration does not wait",
			pacer:        prev,
			pts:          mediacore.PTSUnset,
			epoch:        4,
			now:          5000000,
			wantDeadline: 5000000,
			wantAnchor:   5000000,
		},
		{
			name:         "new epoch starts immediately",
			pacer:        prev,
			pts:          1033333,
			duration:     33333,
			epoch:        5,
			now:          5000000,
			wantDeadline: 5000000,
			wantAnchor:   5000000,
		},
		{
			name:         "slightly late release keeps planned anchor",
			pacer:        prev,
			pts:          1033333,
			duration:     33333,
			epoch:        4,
			now:          5035000,
			wantDeadline: 5033333,
			wantAnchor:   5033333,
		},
		{
			name:         "late frame reanchors at current time",
			pacer:        prev,
			pts:          1033333,
			duration:     33333,
			epoch:        4,
			now:          5100000,
			wantDeadline: 5033333,
			wantAnchor:   5100000,
		},
		{
			name:         "clock regression reanchors without waiting",
			pacer:        prev,
			pts:          1033333,
			duration:     33333,
			epoch:        4,
			now:          4900000,
			wantDeadline: 4900000,
			wantAnchor:   4900000,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			deadline, anchorAt, wait := glwVideoNoAudioDeadline(
				tt.pacer, tt.pts, tt.duration, tt.epoch, tt.now)
			if deadline != tt.wantDeadline || anchorAt != tt.wantAnchor ||
				wait != tt.wantWait {
				t.Fatalf("deadline=%d anchor=%d wait=%t, want deadline=%d anchor=%d wait=%t",
					deadline, anchorAt, wait, tt.wantDeadline, tt.wantAnchor, tt.wantWait)
			}
		})
	}
}

func TestGlwVideoFlushPending(t *testing.T) {
	mp := &mediacore.MediaPipe{Video: &mediacore.MediaQueue{}}
	for _, tc := range []struct {
		cmd  int
		want bool
	}{
		{int(mediacore.MBCtrlPause), false},
		{int(mediacore.MBCtrlFlush), true},
		{int(mediacore.MBCtrlExit), true},
	} {
		mp.Video.CtrlQueue = []*mediacore.MediaBuf{{DataType: tc.cmd}}
		if got := glwVideoFlushPending(mp); got != tc.want {
			t.Fatalf("ctrl %d: pending = %v", tc.cmd, got)
		}
	}
}
