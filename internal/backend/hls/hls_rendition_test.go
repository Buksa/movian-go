package hls

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/czz/movian-go/internal/event"
	fileaccess "github.com/czz/movian-go/internal/fileaccess"
	"github.com/czz/movian-go/internal/libav"
	mediacore "github.com/czz/movian-go/internal/media/core"
	medialibav "github.com/czz/movian-go/internal/media/libav"
	propcore "github.com/czz/movian-go/internal/prop"
)

func TestHLSSeparateAudioSelectionSurvivesBandwidthChanges(t *testing.T) {
	oldSys := libav.GetGlobalLibAVSystem()
	libav.SetGlobalLibAVSystem(libav.NewLibAVSystem())
	defer libav.SetGlobalLibAVSystem(oldSys)
	medialibav.RegisterLibavCodecs()
	for _, format := range []string{"ts", "fmp4"} {
		t.Run(format, func(t *testing.T) {
			files := http.FileServer(http.Dir("testdata/rendition/" + format))
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/a.m3u8" || r.URL.Path == "/b.m3u8" {
					name := r.URL.Path[1:2]
					if format == "fmp4" {
						fmt.Fprintf(w, "#EXTM3U\n#EXT-X-TARGETDURATION:4\n#EXT-X-MAP:URI=\"%s-init.mp4\"\n#EXTINF:4,\n%s-000.m4s\n#EXT-X-ENDLIST\n", name, name)
					} else {
						fmt.Fprintf(w, "#EXTM3U\n#EXT-X-TARGETDURATION:4\n#EXTINF:4,\n%s-000.ts\n#EXT-X-ENDLIST\n", name)
					}
					return
				}
				files.ServeHTTP(w, r)
			}))
			defer server.Close()
			pm := propcore.NewPropManager()
			ms := mediacore.MediaStart(pm)
			mp := mediacore.MpCreate(ms, pm, "rendition", mediacore.MPPrimaable)
			defer mediacore.MpDestroy(mp)
			mp.FAM = fileaccess.NewFileAccessManager(pm, nil)
			mp.FAM.RegisterProtocols()
			mp.BufferLimit = 1 << 24
			h := &hls{MP: mp, BaseURL: server.URL + "/master.m3u8"}
			hlsDemuxerSetup(&h.Primary, h, "primary")
			hlsDemuxerSetup(&h.Audio, h, "audio")
			defer func() { hlsDemuxerClose(mp, &h.Audio); hlsDemuxerClose(mp, &h.Primary); hlsFreeAudioTracks(h) }()
			hlsExtXMedia(h, `TYPE=AUDIO,GROUP-ID="audio",NAME="A",DEFAULT=YES,URI="a.m3u8"`)
			hlsExtXMedia(h, `TYPE=AUDIO,GROUP-ID="audio",NAME="B",DEFAULT=NO,URI="b.m3u8"`)
			mp.Audio.Stream = 1
			h.Audio.Current = hlsSelectDefaultVariant(&h.Audio)
			h.Audio.PendingStream = 1
			mediacore.MpEventSetCallback(mp, hlsEventCallback, h)
			defer mediacore.MpEventSetCallback(mp, nil, nil)
			read := func(want int) {
				t.Helper()
				r := hlsDemuxerGetAudio(h)
				if r.mb == nil {
					t.Fatalf("demux returned code=%d", r.code)
				}
				mb := r.mb
				if e := enqueueBuffer(mp, mp.Audio, mb, h, h.Audio.Current); e != nil {
					t.Fatalf("unexpected event %v", e)
				}
				h.Audio.Mb = mbRef{}
				if mb.Stream != want || mp.Audio.Stream != want || h.Audio.CurrentStream != want {
					t.Fatalf("packet stream=%d decoder stream=%d selected=%d want=%d", mb.Stream, mp.Audio.Stream, h.Audio.CurrentStream, want)
				}
			}
			selectTrack := func(id string) {
				t.Helper()
				e := &event.EventSelectTrack{ID: id, Manual: true}
				e.SetConcrete(e)
				e.Type = event.EVENT_SELECT_AUDIO_TRACK
				mediacore.MpEnqueueEvent(mp, &mediacore.MediaEvent{Type: int(e.Type), Data: e})
			}
			read(1)
			h.Audio.BWUpdated = 1
			h.Audio.BW = 10_000_000
			read(1)
			h.Audio.Req = h.Audio.Current
			selectTrack("hls:2")
			read(2)
			h.Audio.BWUpdated = 1
			h.Audio.BW = 10_000_000
			read(2)
			selectTrack("hls:1")
			read(1)
			hlsSeek(h, 0)
			read(1)
		})
	}
}

func TestHLSMuxedAndSeparateAudioSelection(t *testing.T) {
	medialibav.RegisterLibavCodecs()
	files := http.FileServer(http.Dir("testdata/rendition/ts"))
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/mux.m3u8":
			fmt.Fprint(w, "#EXTM3U\n#EXT-X-TARGETDURATION:4\n#EXTINF:4,\nmux.ts\n#EXT-X-ENDLIST\n")
		case "/b.m3u8":
			fmt.Fprint(w, "#EXTM3U\n#EXT-X-TARGETDURATION:4\n#EXTINF:4,\nb-000.ts\n#EXT-X-ENDLIST\n")
		default:
			files.ServeHTTP(w, r)
		}
	}))
	defer server.Close()
	pm := propcore.NewPropManager()
	ms := mediacore.MediaStart(pm)
	mp := mediacore.MpCreate(ms, pm, "mixed-rendition", mediacore.MPPrimaable)
	defer mediacore.MpDestroy(mp)
	mp.FAM = fileaccess.NewFileAccessManager(pm, nil)
	mp.FAM.RegisterProtocols()
	mp.BufferLimit = 1 << 24
	h := &hls{MP: mp, BaseURL: server.URL + "/master.m3u8"}
	hlsDemuxerSetup(&h.Primary, h, "primary")
	hlsDemuxerSetup(&h.Audio, h, "audio")
	h.CodecH264 = mediacore.MediaCodecCreate(mediacore.CodecID(libav.AVCodecIDH264), 1, nil, nil, nil, mp)
	defer func() {
		hlsDemuxerClose(mp, &h.Audio)
		hlsDemuxerClose(mp, &h.Primary)
		mediacore.MediaCodecDeref(h.CodecH264)
		hlsFreeAudioTracks(h)
	}()
	hlsExtXMedia(h, `TYPE=AUDIO,GROUP-ID="audio",NAME="B",URI="b.m3u8"`)
	h.Primary.Current = hlsAddVariant(h, "mux.m3u8", nil, &h.Primary, "muxed")
	h.Audio.PendingStream = 2
	mp.Audio.Stream = 2
	mediacore.MpEventSetCallback(mp, hlsEventCallback, h)
	defer mediacore.MpEventSetCallback(mp, nil, nil)

	readAudio := func(want int) {
		t.Helper()
		for range 1000 {
			hd, code := getMediaBuf(h)
			if hd == nil {
				t.Fatalf("demux ended before stream %d: code=%d", want, code)
			}
			mb := hd.Mb.mb
			mq := mp.Audio
			if mb.DataType == int(mediacore.MBVideo) {
				mq = mp.Video
			}
			stream := mb.Stream
			if e := enqueueBuffer(mp, mq, mb, h, hd.Current); e != nil {
				t.Fatalf("unexpected event %v", e)
			}
			hd.Mb = mbRef{}
			if mq == mp.Audio && stream == want {
				if mp.Audio.Stream != want {
					t.Fatalf("packet stream=%d decoder stream=%d", stream, mp.Audio.Stream)
				}
				return
			}
		}
		t.Fatalf("no packet from selected stream %d", want)
	}
	selectTrack := func(id string) {
		e := &event.EventSelectTrack{ID: id, Manual: true}
		e.SetConcrete(e)
		e.Type = event.EVENT_SELECT_AUDIO_TRACK
		mediacore.MpEnqueueEvent(mp, &mediacore.MediaEvent{Type: int(e.Type), Data: e})
	}
	readAudio(2)
	selectTrack("hls:1")
	readAudio(1)
	selectTrack("hls:2")
	readAudio(2)
}

func TestHLSFailedAudioRenditionDoesNotSelectAnotherTrack(t *testing.T) {
	h := &hls{MP: &mediacore.MediaPipe{Audio: &mediacore.MediaQueue{}}}
	h.Audio.HLS = h
	selected := &hlsVariant{Name: "selected", AudioStream: 1, Demuxer: &h.Audio}
	other := &hlsVariant{Name: "other", AudioStream: 2, Demuxer: &h.Audio}
	h.Audio.Current = selected
	h.Audio.CurrentStream = 1
	h.Audio.Variants = []*hlsVariant{other, selected}
	for attempt := 1; attempt <= 3; attempt++ {
		hlsBadVariant(selected, hlsErrorSegmentBroken)
		if attempt < 3 && (h.Audio.Req != selected || h.Audio.NoFunctionalStreams) {
			t.Fatalf("attempt %d request=%p failed=%v, want retry of selected track", attempt, h.Audio.Req, h.Audio.NoFunctionalStreams)
		}
		if attempt == 3 && (h.Audio.Req != nil || !h.Audio.NoFunctionalStreams) {
			t.Fatalf("after three failures request=%p failed=%v", h.Audio.Req, h.Audio.NoFunctionalStreams)
		}
	}
}

func TestHLSNoSeparateAudioIsEOF(t *testing.T) {
	h := &hls{MP: &mediacore.MediaPipe{Audio: &mediacore.MediaQueue{}}}
	h.Audio.HLS = h
	h.Audio.PendingStream = 1
	if got := hlsDemuxerGetAudio(h); got.code != codeEOF || got.mb != nil {
		t.Fatalf("no separate audio returned %#v, want EOF", got)
	}
}
