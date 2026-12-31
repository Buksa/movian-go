package glw

import (
	"testing"

	mediacore "github.com/czz/movian-go/internal/media/core"
)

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
