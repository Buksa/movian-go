package glw

import (
	"sync"
	"testing"
	"time"
	"unsafe"

	"github.com/czz/movian-go/internal/arch"
	mediacore "github.com/czz/movian-go/internal/media/core"
)

// fakeAndroidEngine stands for the android engines: start makes an
// androidVideo, reset retires it the way androidReset does.
func fakeAndroidEngine(destroy func()) *glwVideoEngine {
	return &glwVideoEngine{
		gveStart: func(gv *GlwVideo) int {
			gv.gvAux = unsafe.Pointer(&androidVideo{pts: mediacore.PTSUnset})
			return 0
		},
		gveReset: func(gv *GlwVideo) {
			glwAndroidVideoRetire(gv, func(*androidVideo) { destroy() })
		},
	}
}

// frameDueIn returns a pipe and a frame that the audio clock releases after d.
func frameDueIn(d time.Duration) (*GlwVideo, *mediacore.FrameInfo) {
	const clock = 1000000
	mp := &mediacore.MediaPipe{Video: &mediacore.MediaQueue{}}
	mp.AudioClock, mp.AudioClockAvtime, mp.AudioClockEpoch = clock, arch.GetAvtime(), 1
	return &GlwVideo{gvMp: mp}, &mediacore.FrameInfo{PTS: clock + d.Microseconds(), Epoch: 1, Duration: 40000}
}

// deliver runs the delivery as glwVideoInput does and returns once it
// has released the mutex.
func deliver(gv *GlwVideo, fi *mediacore.FrameInfo, gve *glwVideoEngine,
	post func(*androidVideo)) <-chan int {
	started, done := make(chan struct{}), make(chan int, 1)
	go func() {
		gv.gvSurfaceMutex.Lock()
		close(started)
		r := glwAndroidYuvpDeliver(fi, gv, gve, post)
		gv.gvSurfaceMutex.Unlock()
		done <- r
	}()
	<-started
	return done
}

func configure(gv *GlwVideo, gve *glwVideoEngine) {
	gv.gvSurfaceMutex.Lock()
	defer gv.gvSurfaceMutex.Unlock()
	glwVideoConfigure(gv, gve)
}

func TestAndroidYuvpFrameDroppedWhenRendererGoesDuringPacingWait(t *testing.T) {
	gv, fi := frameDueIn(time.Second)
	posted := false
	done := deliver(gv, fi, fakeAndroidEngine(func() {}), func(*androidVideo) { posted = true })

	configure(gv, nil) // gets the mutex only while the frame waits

	if r := <-done; r != -1 || posted {
		t.Fatalf("frame of a destroyed renderer: result %d, posted %v", r, posted)
	}
}

func TestAndroidRendererDestroyWaitsForFrameJob(t *testing.T) {
	gv, fi := frameDueIn(0)
	destroyed := make(chan struct{})
	gve := fakeAndroidEngine(func() { close(destroyed) })
	inPost, release := make(chan struct{}), make(chan struct{})
	done := deliver(gv, fi, gve, func(*androidVideo) {
		close(inPost)
		<-release
	})
	<-inPost
	reset := make(chan struct{})
	go func() {
		configure(gv, nil)
		close(reset)
	}()

	select {
	case <-destroyed:
		t.Fatal("references destroyed while the frame job uses them")
	case <-time.After(100 * time.Millisecond):
	}
	close(release)
	<-reset
	<-done
}

// A widget that is destroyed while its surface is awaited must get the mutex,
// and the wait must end: on stop nothing will create the surface.
func TestAndroidSurfaceWaitEndsWhenWidgetGoes(t *testing.T) {
	gv := &GlwVideo{gvMp: &mediacore.MediaPipe{Video: &mediacore.MediaQueue{}}}
	av := &androidVideo{}
	gv.gvAux = unsafe.Pointer(av)
	asked, done := make(chan struct{}), make(chan uintptr, 1)
	var once sync.Once
	go func() {
		gv.gvSurfaceMutex.Lock()
		defer gv.gvSurfaceMutex.Unlock()
		done <- glwAndroidSurfaceWait(gv, av, nil, func() uintptr {
			once.Do(func() { close(asked) })
			return 0
		})
	}()
	<-asked

	destroyed := make(chan struct{})
	go func() {
		gv.gvSurfaceMutex.Lock() // glwVideoDtor
		gv.w.glwFlags |= glwDestroying
		gv.gvSurfaceMutex.Unlock()
		close(destroyed)
	}()

	select {
	case <-destroyed:
	case <-time.After(5 * time.Second):
		t.Fatal("the widget cannot take the mutex while the surface is awaited")
	}
	if s := <-done; s != 0 {
		t.Fatalf("surface of a destroyed widget: %#x", s)
	}
}

// surfaceWait runs the wait for the surface of mc. get answers from the third
// request on, unless never is set.
func surfaceWait(gv *GlwVideo, av *androidVideo, mc *mediacore.MediaCodec, never bool) <-chan uintptr {
	done, asked := make(chan uintptr, 1), 0
	go func() {
		gv.gvSurfaceMutex.Lock()
		defer gv.gvSurfaceMutex.Unlock()
		done <- glwAndroidSurfaceWait(gv, av, mc, func() uintptr {
			if asked++; asked < 3 || never {
				return 0
			}
			return 7
		})
	}()
	return done
}

// The decoder thread waits for the surface, so the wait must end for whatever
// is queued for it: a seek, a stop and, once the surface is overdue, another
// codec. Without one of these it goes on until the surface is there.
func TestAndroidSurfaceWaitEndsForQueuedWork(t *testing.T) {
	mc, other := &mediacore.MediaCodec{}, &mediacore.MediaCodec{}
	ctrl := func(cmd mediacore.MediaBufDataType) func(*mediacore.MediaPipe) {
		return func(mp *mediacore.MediaPipe) {
			mp.Video.CtrlQueue = []*mediacore.MediaBuf{{DataType: int(cmd)}}
		}
	}
	video := func(mc *mediacore.MediaCodec) func(*mediacore.MediaPipe) {
		return func(mp *mediacore.MediaPipe) {
			mp.Video.DataQueue = []*mediacore.MediaBuf{{DataType: int(mediacore.MBVideo), Codec: mc}}
		}
	}
	for _, tc := range []struct {
		name    string
		queue   func(*mediacore.MediaPipe)
		overdue bool
		want    uintptr
	}{
		{name: "nothing queued", queue: func(*mediacore.MediaPipe) {}, overdue: true, want: 7},
		{name: "seek", queue: ctrl(mediacore.MBCtrlFlush)},
		{name: "stop", queue: ctrl(mediacore.MBCtrlExit)},
		{name: "codec change queued ahead", queue: video(other), want: 7},
		{name: "codec change, surface overdue", queue: video(other), overdue: true},
		{name: "same codec queued", queue: video(mc), overdue: true, want: 7},
	} {
		gv := &GlwVideo{gvMp: &mediacore.MediaPipe{Video: &mediacore.MediaQueue{}}}
		av := &androidVideo{}
		gv.gvAux = unsafe.Pointer(av)
		if tc.overdue {
			av.noSurfaceSince = arch.GetAvtime() - 2*glwSurfaceGrace
		}
		tc.queue(gv.gvMp)

		select {
		case s := <-surfaceWait(gv, av, mc, false):
			if s != tc.want {
				t.Errorf("%s: surface %d, want %d", tc.name, s, tc.want)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("%s: the wait did not end", tc.name)
		}
	}
}

// A stop sent while the surface never comes ends the wait.
func TestAndroidSurfaceWaitEndsOnStop(t *testing.T) {
	mp := mediacore.MpCreate(&mediacore.MediaSystem{}, nil, "test", 0)
	gv := &GlwVideo{gvMp: mp}
	av := &androidVideo{}
	gv.gvAux = unsafe.Pointer(av)
	done := surfaceWait(gv, av, nil, true)

	mediacore.MpSendCmd(mp, mp.Video, int(mediacore.MBCtrlExit))

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the wait did not end")
	}
}

// A renderer that is late is asked for again. One that never comes is given up
// for software, and is then not asked for at every buffer or frame.
func TestAndroidRendererNotMade(t *testing.T) {
	gv := &GlwVideo{}
	asked, late := 0, 1
	gve := &glwVideoEngine{gveReset: func(*GlwVideo) {}}
	gve.gveStart = func(gv *GlwVideo) int {
		return glwAndroidRendererStart(gv, func() *androidVideo {
			if asked++; asked <= late {
				return nil
			}
			return &androidVideo{}
		})
	}
	codec := func() (*androidVideo, int) {
		gv.gvSurfaceMutex.Lock()
		defer gv.gvSurfaceMutex.Unlock()
		return glwAndroidCodecRenderer(gv, gve)
	}

	if av, r := codec(); av != nil || r != mediacore.SurfaceWaitCancelled {
		t.Fatalf("late renderer: %v, %d, want another try", av, r)
	}
	if av, _ := codec(); av == nil || gv.gvRendererFailures != 0 {
		t.Fatalf("second try: renderer %v, failures %d", av, gv.gvRendererFailures)
	}

	configure(gv, nil)
	gv.gvAux, asked, late = nil, 0, 100
	for i := 1; i < glwRendererTries; i++ {
		if _, r := codec(); r != mediacore.SurfaceWaitCancelled {
			t.Fatalf("try %d: answer %d", i, r)
		}
	}
	for range 3 {
		if _, r := codec(); r != 0 {
			t.Fatalf("renderer that never comes: answer %d, want 0", r)
		}
	}
	if asked != glwRendererTries {
		t.Fatalf("asked %d times, want %d", asked, glwRendererTries)
	}
	gv.gvRendererRetryAt = 0 // the pause is over
	codec()
	if asked != glwRendererTries+1 {
		t.Fatalf("asked %d times after the pause, want one more", asked)
	}
}
