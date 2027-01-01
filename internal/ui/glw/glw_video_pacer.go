package glw

import mediacore "github.com/czz/movian-go/internal/media/core"

// Five seconds preserves long VFR gaps while bounding discontinuity and fallback waits.
const glwVideoMaxPTSDelta = int64(5000000)

// A frame further ahead of audio than this is not waited for: a video gap can
// last an HLS segment or so, while a corrupt timestamp would freeze the picture.
const glwVideoMaxAudioLead = int64(30000000)

type glwVideoPacer struct {
	valid      bool
	pts        int64
	epoch      int
	releasedAt int64
}

// glwVideoNoAudioDeadline returns the deadline and release anchor for the
// current frame. A wake less than one interval late keeps the planned anchor;
// a stall or clock regression reanchors at now. PTS jumps over five seconds
// fall back to a duration capped at five seconds.
func glwVideoNoAudioDeadline(p glwVideoPacer, pts, duration int64,
	epoch int, now int64) (deadline, anchorAt int64, wait bool) {
	if !p.valid || p.epoch != epoch {
		return now, now, false
	}

	interval := int64(0)
	if p.pts != mediacore.PTSUnset && pts != mediacore.PTSUnset {
		delta := pts - p.pts
		if delta > 0 && delta <= glwVideoMaxPTSDelta {
			interval = delta
		}
	}
	if interval <= 0 && duration > 0 {
		interval = duration
	}
	if interval > glwVideoMaxPTSDelta {
		interval = glwVideoMaxPTSDelta
	}
	if interval <= 0 {
		return now, now, false
	}
	if now < p.releasedAt {
		return now, now, false
	}

	deadline = p.releasedAt + interval
	if now < deadline {
		return deadline, deadline, true
	}
	if now-deadline < interval {
		return deadline, deadline, false
	}
	return deadline, now, false
}

// glwVideoAndroidDeadline follows audio when the clocks agree and bounds
// catch-up to twice the frame rate when video is late.
// Go extension: C does not pace the Android no-audio or catch-up paths.
func glwVideoAndroidDeadline(p glwVideoPacer, pts, duration int64,
	epoch int, audioClock, audioEpoch, now int64) (deadline, anchor int64, wait, pacing bool) {
	if int64(epoch) == audioEpoch && pts != mediacore.PTSUnset &&
		pts-audioClock <= glwVideoMaxAudioLead {
		if pts >= audioClock-100000 {
			if pts > audioClock {
				return now + pts - audioClock, 0, true, false
			}
			return now, 0, false, false
		}
		if p.valid && p.epoch == epoch && p.pts != mediacore.PTSUnset {
			step := pts - p.pts
			if step > 0 && step <= glwVideoMaxPTSDelta {
				pts = p.pts + step/2
			}
		}
		if duration > 1 {
			duration /= 2
		}
	}
	deadline, anchor, wait = glwVideoNoAudioDeadline(p, pts, duration, epoch, now)
	return deadline, anchor, wait, true
}

func (p *glwVideoPacer) markReleased(pts int64, epoch int, anchorAt int64) {
	*p = glwVideoPacer{
		valid:      true,
		pts:        pts,
		epoch:      epoch,
		releasedAt: anchorAt,
	}
}

// glwVideoFlushPending reports a queued flush or exit: the video decoder thread
// cannot take it while it waits for a frame to become due.
func glwVideoFlushPending(mp *mediacore.MediaPipe) bool {
	mp.Mutex.Lock()
	defer mp.Mutex.Unlock()
	for _, mb := range mp.Video.CtrlQueue {
		if mb.DataType == int(mediacore.MBCtrlFlush) || mb.DataType == int(mediacore.MBCtrlExit) {
			return true
		}
	}
	return false
}

// glwVideoCodecChangePending reports whether video of a codec other than mc is
// queued.
func glwVideoCodecChangePending(mp *mediacore.MediaPipe, mc *mediacore.MediaCodec) bool {
	mp.Mutex.Lock()
	defer mp.Mutex.Unlock()
	for _, mb := range mp.Video.DataQueue {
		if mb.DataType == int(mediacore.MBVideo) && mb.Codec != nil && mb.Codec != mc {
			return true
		}
	}
	return false
}
