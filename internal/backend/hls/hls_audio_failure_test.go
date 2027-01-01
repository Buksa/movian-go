package hls

import (
	"encoding/binary"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	backendcore "github.com/czz/movian-go/internal/backend/core"
	"github.com/czz/movian-go/internal/event"
	fileaccess "github.com/czz/movian-go/internal/fileaccess"
	mc "github.com/czz/movian-go/internal/media/core"
	ml "github.com/czz/movian-go/internal/media/libav"
	"github.com/czz/movian-go/internal/metadata"
	prop "github.com/czz/movian-go/internal/prop"
	"github.com/czz/movian-go/internal/trace"
)

type audioFailureRig struct {
	h    *hls
	mp   *mc.MediaPipe
	hits map[string]int
	mu   sync.Mutex
}

func newAudioFailureRig(t *testing.T, fail func(string, int) bool) *audioFailureRig {
	t.Helper()
	ml.RegisterLibavCodecs()
	r := &audioFailureRig{hits: map[string]int{}}
	files := http.FileServer(http.Dir("testdata/rendition/ts"))
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		p := req.URL.Path
		if p == "/a.m3u8" || p == "/b.m3u8" {
			fmt.Fprint(w, "#EXTM3U\n#EXT-X-TARGETDURATION:4\n")
			for i := range 4 {
				fmt.Fprintf(w, "#EXTINF:4,\n%s%d.ts\n", p[1:2], i)
			}
			fmt.Fprint(w, "#EXT-X-ENDLIST\n")
			return
		}
		r.mu.Lock()
		r.hits[p]++
		n := r.hits[p]
		r.mu.Unlock()
		if fail(p, n) {
			http.NotFound(w, req)
			return
		}
		req.URL.Path = "/" + p[1:2] + "-000.ts"
		files.ServeHTTP(w, req)
	}))
	t.Cleanup(s.Close)
	pm := prop.NewPropManager()
	ms := mc.MediaStart(pm)
	r.mp = mc.MpCreate(ms, pm, "audio-failure", mc.MPPrimaable)
	t.Cleanup(func() { mc.MpDestroy(r.mp) })
	r.mp.FAM = fileaccess.NewFileAccessManager(pm, nil)
	r.mp.FAM.RegisterProtocols()
	r.mp.BufferLimit = 1 << 27
	r.h = &hls{MP: r.mp, BaseURL: s.URL + "/master.m3u8"}
	h := r.h
	hlsDemuxerSetup(&h.Primary, h, "primary")
	hlsDemuxerSetup(&h.Audio, h, "audio")
	t.Cleanup(func() {
		mc.MpEventSetCallback(r.mp, nil, nil)
		hlsDemuxerClose(r.mp, &h.Audio)
		hlsDemuxerClose(r.mp, &h.Primary)
		hlsFreeAudioTracks(h)
	})
	hlsExtXMedia(h, `TYPE=AUDIO,GROUP-ID="audio",NAME="A",URI="a.m3u8"`)
	hlsExtXMedia(h, `TYPE=AUDIO,GROUP-ID="audio",NAME="B",URI="b.m3u8"`)
	r.mp.Audio.Stream = 1
	h.Audio.Current = hlsSelectDefaultVariant(&h.Audio)
	h.Audio.PendingStream = 1
	mc.MpEventSetCallback(r.mp, hlsEventCallback, h)
	return r
}
func (r *audioFailureRig) next(t *testing.T) mbRef {
	t.Helper()
	b := hlsDemuxerGetAudio(r.h)
	if b.mb != nil {
		if e := enqueueBuffer(r.mp, r.mp.Audio, b.mb, r.h, r.h.Audio.Current); e != nil {
			t.Fatalf("event %v", e)
		}
		r.h.Audio.Mb = mbRef{}
	}
	return b
}
func (r *audioFailureRig) selectTrack(id string) {
	e := &event.EventSelectTrack{ID: id, Manual: true}
	e.SetConcrete(e)
	e.Type = event.EVENT_SELECT_AUDIO_TRACK
	mc.MpEnqueueEvent(r.mp, &mc.MediaEvent{Type: int(e.Type), Data: e})
}

func TestFailedAudioKeepsVideoAndAllowsAnotherTrack(t *testing.T) {
	for _, tc := range []struct {
		name, broken string
		videoFirst   bool
	}{
		{"audio fails before video", "/a0.ts", false},
		{"video held before audio fails", "/a0.ts", true},
		{"audio fails after startup", "/a1.ts", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newAudioFailureRig(t, func(p string, _ int) bool { return p == tc.broken })
			h, mp := r.h, r.mp
			mp.HoldFlags = mc.MPHoldSync
			mp.HoldGate = 1
			h.Primary.Current = &hlsVariant{Demuxer: &h.Primary}
			if tc.videoFirst {
				video := mc.MediaBufAllocUnlocked(mp, 1)
				video.DataType = int(mc.MBVideo)
				video.DTS, video.PTS, video.Flags.Keyframe = 1000000, 1000000, true
				enqueueBuffer(mp, mp.Video, video, h, h.Primary.Current)
			}
			for i := 0; i < 10000 && !h.Audio.NoFunctionalStreams; i++ {
				r.next(t)
			}
			if !h.Audio.NoFunctionalStreams {
				t.Fatal("broken rendition never exhausted")
			}
			if h.Audio.Current != nil {
				t.Fatal("failed audio remained active and blocks the video")
			}
			if tc.videoFirst && mp.HoldFlags&mc.MPHoldSync != 0 {
				t.Fatal("already queued video remained held after audio failed")
			}
			video := mc.MediaBufAllocUnlocked(mp, 1)
			video.DataType = int(mc.MBVideo)
			video.DTS = 1000000
			video.PTS = 1000000
			video.Flags.Keyframe = true
			h.Primary.Mb = mbRef{mb: video}
			hd, code := getMediaBuf(h)
			if code != 0 || hd != &h.Primary {
				t.Fatalf("video unavailable hd=%p code=%d", hd, code)
			}
			if e := enqueueBuffer(mp, mp.Video, video, h, h.Primary.Current); e != nil {
				t.Fatal("video enqueue interrupted")
			}
			h.Primary.Mb = mrefEOF
			if mp.HoldFlags&mc.MPHoldSync != 0 {
				t.Fatal("video held waiting for failed audio")
			}
			if _, code = getMediaBuf(h); code != codeEOF {
				t.Fatalf("video did not reach EOF: %d", code)
			}
			hlsSeek(h, 0)
			if len(h.AudioTracks) != 2 || !h.Audio.NoFunctionalStreams {
				t.Fatal("seek changed the failed audio state or track list")
			}
			r.selectTrack("hls:2")
			found := false
			scratch := make([]byte, 8<<20)
			for range 10000 {
				b := r.next(t)
				if b.mb != nil {
					if b.mb.Stream != 2 || mp.Audio.Stream != 2 || b.mb.Flags.Skip || len(b.mb.Data) == 0 {
						t.Fatalf("selected track unusable stream=%d wanted=%d skip=%v size=%d", b.mb.Stream, mp.Audio.Stream, b.mb.Flags.Skip, len(b.mb.Data))
					}
					pcm, _, format, _, _, _, got, err := ml.AudioFrameDecodeInto(
						b.mb.Codec.Ctx, b.mb.Data, b.mb.PTS, b.mb.DTS, scratch)
					if err != nil {
						t.Fatalf("decode selected track: %v", err)
					}
					if got {
						if format != 8 {
							t.Fatalf("unexpected decoded sample format %d", format)
						}
						for offset := 0; offset+4 <= len(pcm); offset += 4 {
							sample := math.Float32frombits(binary.NativeEndian.Uint32(pcm[offset:]))
							if math.Abs(float64(sample)) > 0.001 {
								found = true
								break
							}
						}
					}
					if found {
						break
					}
				}
			}
			if !found {
				t.Fatal("alternate track did not produce nonzero decoded audio")
			}
			r.selectTrack("hls:1")
			r.next(t)
			for i := 0; i < 10000 && !h.Audio.NoFunctionalStreams; i++ {
				r.next(t)
			}
			if !h.Audio.NoFunctionalStreams {
				t.Fatal("reselected broken track did not stop retrying")
			}
			r.selectTrack("hls:1")
			r.next(t)
			if h.Audio.NoFunctionalStreams || h.Audio.Current == nil {
				t.Fatal("explicitly reselecting the broken track did not retry it")
			}
		})
	}
}

func TestFailedAudioPlaybackReachesVideoEOF(t *testing.T) {
	r := newAudioFailureRig(t, func(p string, _ int) bool { return p == "/a0.ts" })
	h, mp := r.h, r.mp
	h.mm = metadata.NewMetadataManager(mp.PropRoot.Manager(), nil)
	h.ts = trace.NewTraceSystem(mp.PropRoot.Manager())
	mp.Sys.VS.VideoBufferSize = 16
	videoVariant := &hlsVariant{
		Demuxer: &h.Primary, Loaded: time.Now().Unix(), Frozen: true,
	}
	h.Primary.Variants = []*hlsVariant{videoVariant}
	video := mc.MediaBufAllocUnlocked(mp, 1)
	video.DataType, video.DTS, video.PTS, video.Flags.Keyframe = int(mc.MBVideo), 1000000, 1000000, true
	h.Primary.Mb = mbRef{mb: video}

	var stopped, delivered bool
	var worker sync.WaitGroup
	worker.Add(1)
	go func() {
		defer worker.Done()
		mp.Mutex.Lock()
		defer mp.Mutex.Unlock()
		for !stopped {
			if len(mp.Video.DataQueue) > 0 && mp.HoldFlags&mc.MPHoldSync == 0 {
				mb := mp.Video.DataQueue[0]
				mp.Video.DataQueue = mp.Video.DataQueue[1:]
				mp.Video.PacketsCurrent--
				mp.BufferCurrent -= mc.MbBufferedSize(mb)
				delivered = mb == video
				mc.MpSetClrFlagsLocked(mp, mc.MPCanSeek, 0)
				mc.MediaBufFreeLocked(mp, mb)
				mp.Backpressure.Broadcast()
				continue
			}
			mp.Video.Avail.Wait()
		}
	}()
	defer func() {
		mp.Mutex.Lock()
		stopped = true
		mp.Video.Avail.Broadcast()
		mp.Mutex.Unlock()
		worker.Wait()
	}()

	result, err := hlsPlay(h, mp, &backendcore.VideoArgs{
		Flags: backendcore.BackendVideoNoAudio | backendcore.BackendVideoNoSubtitleScan,
	})
	if err != nil {
		t.Fatalf("video playback stopped on audio failure: %v", err)
	}
	if result == nil || result.Type != int(event.EVENT_EOF) || !delivered {
		t.Fatalf("result=%v video delivered=%v, want video then EOF", result, delivered)
	}
}

func TestFailedAudioOnlyStillReturnsError(t *testing.T) {
	r := newAudioFailureRig(t, func(p string, _ int) bool { return p == "/a0.ts" })
	r.h.Primary.Mb = mrefEOF
	_, err := hlsPlay(r.h, r.mp, &backendcore.VideoArgs{
		Flags: backendcore.BackendVideoNoAudio | backendcore.BackendVideoNoSubtitleScan,
	})
	if err == nil {
		t.Fatal("audio-only playback did not report the failed rendition")
	}
}

func TestLaterAudioSegmentEndsFailureRun(t *testing.T) {
	h := &hls{}
	h.Audio.HLS = h
	hv := &hlsVariant{Demuxer: &h.Audio}
	segment := func(seq int) *hlsSegment { return &hlsSegment{Variant: hv, Seq: seq} }
	fail := func(seq int) {
		hv.CurrentSeg = segment(seq)
		hlsBadVariant(hv, hlsErrorSegmentBroken)
	}
	complete := func(seq, want int) {
		t.Helper()
		hlsSegmentComplete(segment(seq))
		if hv.CorruptionsLast != want {
			t.Fatalf("after segment %d: failures=%d, want %d", seq, hv.CorruptionsLast, want)
		}
	}

	fail(3)
	complete(2, 1) // a replayed segment
	complete(5, 0) // the retry skipped past the failed one
	fail(3)
	fail(5)
	complete(4, 2) // still before the furthest failure
	complete(5, 0)
	fail(5)
	hv.CorruptTimer = 0 // the run expired
	fail(3)
	complete(3, 0)
}

func TestThreeTransientAudioFailuresDoNotAccumulate(t *testing.T) {
	r := newAudioFailureRig(t, func(p string, n int) bool { return n == 1 && (p == "/a1.ts" || p == "/a2.ts" || p == "/a3.ts") })
	for i := 0; i < 10000; i++ {
		b := r.next(t)
		if r.h.Audio.NoFunctionalStreams {
			t.Fatal("independent transient failures exhausted audio")
		}
		if b.code == codeEOF {
			r.mu.Lock()
			defer r.mu.Unlock()
			for _, p := range []string{"/a1.ts", "/a2.ts", "/a3.ts"} {
				if r.hits[p] < 2 {
					t.Fatalf("%s hits=%d", p, r.hits[p])
				}
			}
			return
		}
	}
	t.Fatal("audio did not reach EOF")
}

// After a seek back, a segment before the old failure must be able to end a run.
func TestSeekEndsAudioFailureRun(t *testing.T) {
	r := newAudioFailureRig(t, func(p string, n int) bool { return n == 1 && (p == "/a0.ts" || p == "/a1.ts" || p == "/a3.ts") })
	hits := func(p string) int {
		r.mu.Lock()
		defer r.mu.Unlock()
		return r.hits[p]
	}
	hlsSeek(r.h, 13000000)
	for i := 0; i < 10000 && hits("/a3.ts") == 0; i++ {
		r.next(t)
	}
	hlsSeek(r.h, 0)
	for i := 0; i < 10000; i++ {
		b := r.next(t)
		if r.h.Audio.NoFunctionalStreams {
			t.Fatal("failures before and after the seek muted the track")
		}
		if b.code == codeEOF {
			if hits("/a0.ts") < 2 || hits("/a1.ts") < 2 {
				t.Fatalf("no failure after the seek: %v", r.hits)
			}
			return
		}
	}
	t.Fatal("audio did not reach EOF")
}

func TestAudioPendingSelectionConcurrentWithDemuxer(t *testing.T) {
	mp := &mc.MediaPipe{Audio: &mc.MediaQueue{}}
	h := &hls{MP: mp}
	h.Audio.HLS = h
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < 1000; i++ {
			e := &event.EventSelectTrack{ID: fmt.Sprintf("hls:%d", i%2+1)}
			e.SetConcrete(e)
			e.Type = event.EVENT_SELECT_AUDIO_TRACK
			mp.Mutex.Lock()
			hlsEventCallback(mp, h, &mc.MediaEvent{Type: int(e.Type), Data: e})
			mp.Mutex.Unlock()
		}
	}()
	for range 1000 {
		hlsDemuxerGetAudio(h)
	}
	wg.Wait()
}
