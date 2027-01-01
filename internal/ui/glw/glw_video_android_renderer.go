package glw

// The part of the android video engines that decides who may use the
// Java VideoRenderer. It has no build tag so that the host tests can
// drive the ordering without JNI.

import (
	"sync"
	"time"
	"unsafe"

	"github.com/czz/movian-go/internal/arch"
	mediacore "github.com/czz/movian-go/internal/media/core"
)

// androidVideo — C: android_video_t (glw_video_android.c:34-42).
type androidVideo struct {
	// Both are JNI global references: androidStart makes them and the
	// destroy job of androidReset deletes them.
	videoRenderer      unsafe.Pointer // C: av_VideoRenderer (jobject)
	videoRendererClass unsafe.Pointer // C: av_VideoRendererClass (jclass)

	// post is held while a frame job uses the two references outside
	// gvSurfaceMutex; destroying them takes it first.
	post sync.Mutex

	pts          int64 // C: av_pts
	noAudioPacer glwVideoPacer
	nextPTSValid bool

	displayRect glwRect // C: av_display_rect

	noSurfaceSince int64 // first unanswered request for the Surface
}

// glwAndroidVideoRetire detaches the renderer from gv and destroys it
// once no frame job uses it. Caller holds gvSurfaceMutex.
func glwAndroidVideoRetire(gv *GlwVideo, destroy func(av *androidVideo)) {
	av := (*androidVideo)(gv.gvAux)
	if av == nil {
		return
	}
	gv.gvAux = nil
	av.post.Lock()
	defer av.post.Unlock()
	destroy(av)
}

// glwSurfaceGrace is how long the renderer may take to make its Surface before
// a codec change queued behind ends the wait. The demuxer queues far ahead, so
// without it a change already queued would drop the codec that is starting.
const glwSurfaceGrace = 1000000 // µs

// glwAndroidSurfaceWait asks get for the Java Surface of mc until there is one.
// It gives up with 0 when the widget goes, the renderer changes, a flush or the
// exit is pending, or, after the grace, another codec is queued. The decoder
// thread is the one waiting, so nothing queued can be handled until it returns.
// Entered and left with gvSurfaceMutex held, which it releases between tries:
// the UI thread creates the surface, and on stop it waits for that mutex.
func glwAndroidSurfaceWait(gv *GlwVideo, av *androidVideo, mc *mediacore.MediaCodec,
	get func() uintptr) uintptr {
	for gv.w.glwFlags&glwDestroying == 0 && gv.gvAux == unsafe.Pointer(av) {
		if s := get(); s != 0 {
			av.noSurfaceSince = 0
			return s
		}
		if av.noSurfaceSince == 0 {
			av.noSurfaceSince = arch.GetAvtime()
		}
		late := arch.GetAvtime()-av.noSurfaceSince > glwSurfaceGrace
		gv.gvSurfaceMutex.Unlock()
		abort := glwVideoFlushPending(gv.gvMp) ||
			late && glwVideoCodecChangePending(gv.gvMp, mc)
		if !abort {
			time.Sleep(10 * time.Millisecond)
		}
		gv.gvSurfaceMutex.Lock()
		if abort {
			break
		}
	}
	return 0
}

// glwAndroidYuvpDeliver — C: android_yuvp_deliver
// (glw_video_android.c:140-218): waits on the audio clock, then posts
// the frame. Entered and left with gvSurfaceMutex held; it is released
// for the wait and for post, and the engine can change during both.
func glwAndroidYuvpDeliver(fi *mediacore.FrameInfo, gv *GlwVideo,
	gve *glwVideoEngine, post func(av *androidVideo)) int {
	if gv.w.glwFlags&glwDestroying != 0 {
		return -1
	}
	if glwVideoConfigure(gv, gve) != 0 {
		return -1
	}
	av := (*androidVideo)(gv.gvAux)
	if av == nil {
		return -1
	}
	mp := gv.gvMp

	var aclock, pts int64
	var aEpoch int64
	noAudioPacing := false

	for { // C: recheck:
		if gv.w.glwFlags&glwDestroying != 0 {
			return -1
		}
		now := arch.GetAvtime()
		mp.ClockMutex.Lock()
		aclock = mp.AudioClock + now - mp.AudioClockAvtime + mp.AVDelta
		aEpoch = mp.AudioClockEpoch
		mp.ClockMutex.Unlock()

		pts = fi.PTS
		deadline, _, wait, pacing := glwVideoAndroidDeadline(
			av.noAudioPacer, pts, fi.Duration, fi.Epoch, aclock, aEpoch, now)
		if !pacing {
			av.noAudioPacer = glwVideoPacer{}
		}
		if wait {
			waittime := deadline - now
			if waittime > 100000 {
				waittime = 100000
			}
			gv.gvSurfaceMutex.Unlock()
			abort := glwVideoFlushPending(mp)
			if !abort {
				time.Sleep(time.Duration(waittime) * time.Microsecond)
			}
			gv.gvSurfaceMutex.Lock()
			if abort || gv.gvAux != unsafe.Pointer(av) {
				return -1
			}
			continue
		}
		noAudioPacing = pacing
		break
	}

	av.pts = pts

	// C: hts_mutex_unlock(&gv->gv_surface_mutex) around the blocking
	// ANativeWindow_lock (glw_video_android.c:224-226); here the whole
	// posted job contains it — dequeueBuffer may wait for the consumer
	// and must not hold the GL renderer out of the mutex.
	av.post.Lock()
	gv.gvSurfaceMutex.Unlock()
	post(av)
	av.post.Unlock()
	gv.gvSurfaceMutex.Lock()

	if noAudioPacing {
		_, anchorAt, _, _ := glwVideoAndroidDeadline(
			av.noAudioPacer, fi.PTS, fi.Duration, fi.Epoch, aclock, aEpoch, arch.GetAvtime())
		av.noAudioPacer.markReleased(fi.PTS, fi.Epoch, anchorAt)
	}
	return 0
}
