package hls

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"sync/atomic"
	"testing"

	fileaccess "github.com/czz/movian-go/internal/fileaccess"
	mc "github.com/czz/movian-go/internal/media/core"
	ml "github.com/czz/movian-go/internal/media/libav"
	prop "github.com/czz/movian-go/internal/prop"
)

func TestLiveAudioPlaylistFailureExhaustsRetries(t *testing.T) {
	data, err := os.ReadFile("testdata/rendition/ts/a-000.ts")
	if err != nil {
		t.Fatal(err)
	}
	var loads atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/a.m3u8" {
			if loads.Add(1) > 1 {
				http.NotFound(w, r)
				return
			}
			fmt.Fprint(w, "#EXTM3U\n#EXT-X-TARGETDURATION:1\n#EXT-X-SERVER-CONTROL:CAN-BLOCK-RELOAD=YES\n#EXTINF:1,\na.ts\n")
			return
		}
		_, _ = w.Write(data)
	}))
	defer server.Close()
	ml.RegisterLibavCodecs()
	pm := prop.NewPropManager()
	ms := mc.MediaStart(pm)
	mp := mc.MpCreate(ms, pm, "live-reload", mc.MPPrimaable)
	defer mc.MpDestroy(mp)
	mp.FAM = fileaccess.NewFileAccessManager(pm, nil)
	mp.FAM.RegisterProtocols()
	mp.BufferLimit = 1 << 27
	mp.Audio.Stream = 1
	h := &hls{MP: mp, BaseURL: server.URL + "/master.m3u8"}
	hlsDemuxerSetup(&h.Primary, h, "primary")
	hlsDemuxerSetup(&h.Audio, h, "audio")
	defer func() { hlsDemuxerClose(mp, &h.Audio); hlsDemuxerClose(mp, &h.Primary) }()
	v := hlsAddVariant(h, "a.m3u8", nil, &h.Audio, "A")
	v.AudioStream = 1
	h.Audio.Current = v
	h.Audio.CurrentStream = 1
	h.Audio.PendingStream = 1
	for i := 0; i < 10000 && loads.Load() < 6 && !h.Audio.NoFunctionalStreams; i++ {
		b := hlsDemuxerGetAudio(h)
		if b.mb != nil {
			enqueueBuffer(mp, mp.Audio, b.mb, h, h.Audio.Current)
			h.Audio.Mb = mbRef{}
		}
	}
	if !h.Audio.NoFunctionalStreams {
		t.Fatalf("audio still active after %d playlist loads", loads.Load())
	}
	if loads.Load() != 4 {
		t.Fatalf("playlist loads=%d, want initial success and three failures", loads.Load())
	}
}

func TestSeekTargetAfterAudioFailureAndDuringOpen(t *testing.T) {
	for _, tc := range []struct {
		name            string
		failed, pending bool
	}{
		{"failed rendition", true, false},
		{"opening rendition", false, false},
		{"selection pending", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newAudioFailureRig(t, func(p string, _ int) bool { return tc.failed && p == "/a0.ts" })
			h, mp := r.h, r.mp
			if tc.failed {
				for i := 0; i < 10000 && !h.Audio.NoFunctionalStreams; i++ {
					r.next(t)
				}
				if !h.Audio.NoFunctionalStreams {
					t.Fatal("audio did not fail")
				}
			}
			hlsSeek(h, 1000000)
			if tc.pending {
				r.selectTrack("hls:2")
			}
			h.Primary.Current = &hlsVariant{Demuxer: &h.Primary}
			v := mc.MediaBufAllocUnlocked(mp, 1)
			v.DataType = int(mc.MBVideo)
			v.DTS = 13000000
			v.PTS = 13000000
			v.Flags.Keyframe = true
			v.Sequence = 4
			enqueueBuffer(mp, mp.Video, v, h, h.Primary.Current)
			if tc.pending {
				if h.Audio.SeekToSegment != 1000000 {
					t.Fatalf("pending selection lost seek target: %d", h.Audio.SeekToSegment)
				}
				r.next(t)
				r.mu.Lock()
				defer r.mu.Unlock()
				if r.hits["/b0.ts"] == 0 {
					t.Fatalf("pending selection ignored seek target: %v", r.hits)
				}
				return
			}
			if tc.failed {
				if h.Audio.SeekToSegment != mc.PTSUnset {
					t.Fatalf("failed audio retained old seek target %d", h.Audio.SeekToSegment)
				}
				r.selectTrack("hls:2")
				r.next(t)
				r.mu.Lock()
				defer r.mu.Unlock()
				if r.hits["/b3.ts"] == 0 {
					t.Fatalf("selected rendition opened %v, want b3.ts", r.hits)
				}
				return
			}
			if h.Audio.SeekToSegment != 1000000 {
				t.Fatalf("opening audio lost seek target: %d", h.Audio.SeekToSegment)
			}
			r.next(t)
			r.mu.Lock()
			defer r.mu.Unlock()
			if r.hits["/a0.ts"] == 0 {
				t.Fatalf("opening rendition ignored seek target: %v", r.hits)
			}
		})
	}
}
