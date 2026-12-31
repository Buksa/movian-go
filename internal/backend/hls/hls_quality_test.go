package hls

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/czz/movian-go/internal/arch"
	"github.com/czz/movian-go/internal/nls"

	backendcore "github.com/czz/movian-go/internal/backend/core"
	"github.com/czz/movian-go/internal/event"
	fileaccesscore "github.com/czz/movian-go/internal/fileaccess"
	mediacore "github.com/czz/movian-go/internal/media/core"
	"github.com/czz/movian-go/internal/metadata"
	propcore "github.com/czz/movian-go/internal/prop"
)

func TestHLSPublishedQualities(t *testing.T) {
	nls.LoadTranslation("Auto", 0, "Авто")
	defer nls.LoadTranslation("Auto", 0, "")

	pm := propcore.NewPropManager()
	root := pm.CreateRoot("root")
	tracks := pm.CreateRoot("audiostreams")
	low := &hlsVariant{Bitrate: 640_000, Width: 640, Height: 360}
	high := &hlsVariant{Bitrate: 1_920_000, Width: 1920, Height: 1080}
	equal := &hlsVariant{Bitrate: high.Bitrate, Width: 1280, Height: 720}
	audio := &hlsVariant{Bitrate: 2_000_000, AudioOnly: true}
	h := &hls{
		MP:      &mediacore.MediaPipe{PropRoot: root, PropAudioTracks: tracks},
		Primary: hlsDemuxer{Variants: []*hlsVariant{low, high, equal, audio}},
	}

	hlsPublishQualities(h)
	want := []string{"hlsv:auto", "hlsv:1", "hlsv:2", "hlsv:3"}
	if len(h.QualityTracks) != len(want) {
		t.Fatalf("published %d qualities, want %d", len(h.QualityTracks), len(want))
	}
	for i, qt := range h.QualityTracks {
		if qt.URL != want[i] {
			t.Errorf("quality %d URL = %q, want %q", i, qt.URL, want[i])
		}
		if autosel := qt.Trackprop.GetChild("autosel"); autosel == nil || autosel.GetInt() != 0 {
			t.Errorf("quality %q autosel = %v, want 0", qt.URL, autosel)
		}
		marker := qt.Trackprop.GetChild("hlsvSelected")
		wantMarker := 0
		if i == 0 {
			wantMarker = 1
		}
		if marker == nil || marker.GetInt() != wantMarker {
			t.Errorf("quality %q marker = %v, want %d", qt.URL, marker, wantMarker)
		}
	}
	if h.QualityTracks[1].Variant != high ||
		h.QualityTracks[2].Variant != equal ||
		h.QualityTracks[3].Variant != low {
		t.Fatalf("published variants are not best-first: %#v", h.QualityTracks)
	}
	if got := h.QualityTracks[0].Trackprop.GetChild("title").GetString(); got != "Авто" {
		t.Fatalf("Auto title = %q, want translated Auto", got)
	}
	if got := h.QualityTracks[0].Trackprop.GetChild("hlsvSelected").GetInt(); got != 1 {
		t.Fatalf("initial Auto marker = %d, want 1", got)
	}
	scores := make([]int, len(h.QualityTracks))
	for i, qt := range h.QualityTracks {
		scores[i] = qt.Trackprop.GetChild("basescore").GetInt()
		if i > 0 && scores[i-1] <= scores[i] {
			t.Fatalf("menu basescores are not descending: %v", scores)
		}
	}

	single := &hls{
		MP:      h.MP,
		Primary: hlsDemuxer{Variants: []*hlsVariant{low}},
	}
	hlsPublishQualities(single)
	if len(single.QualityTracks) != 0 {
		t.Fatalf("single variant published %d quality tracks, want none", len(single.QualityTracks))
	}
}

func TestHLSQualityVariants(t *testing.T) {
	low := &hlsVariant{Bitrate: 640_000, Width: 640, Height: 360}
	high := &hlsVariant{Bitrate: 1_920_000, Width: 1920, Height: 1080}
	equal := &hlsVariant{Bitrate: high.Bitrate, Width: 1280, Height: 720}
	audio := &hlsVariant{Bitrate: 2_000_000, AudioOnly: true}

	if got := hlsQualityVariants([]*hlsVariant{low}); len(got) != 0 {
		t.Fatalf("one variant produced %d qualities, want none", len(got))
	}
	if got := hlsQualityVariants([]*hlsVariant{low, audio}); len(got) != 0 {
		t.Fatalf("one video variant plus audio-only produced %d qualities, want none", len(got))
	}
	got := hlsQualityVariants([]*hlsVariant{low, high, equal, audio})
	if len(got) != 3 || got[0] != high || got[1] != equal || got[2] != low {
		t.Fatalf("quality order = %#v, want high, equal-bandwidth 720p, low", got)
	}
}

func TestHLSManualQualityHoldsAgainstBandwidthAndAutoResumes(t *testing.T) {
	high := &hlsVariant{Bitrate: 2_000_000}
	medium := &hlsVariant{Bitrate: 1_000_000, DemuxerPrivate: &tsDemuxer{}}
	low := &hlsVariant{Bitrate: 400_000}
	for _, tc := range []struct {
		name string
		bw   int
		want *hlsVariant
	}{
		{name: "down", bw: 500_000, want: low},
		{name: "up", bw: 3_000_000, want: high},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := &hls{
				Primary: hlsDemuxer{
					Current: medium, Variants: []*hlsVariant{high, medium, low},
					BW: tc.bw, BWUpdated: 1,
				},
				QualityTracks: []*hlsQualityTrack{
					{Variant: low, URL: "hlsv:low"},
				},
			}
			h.Primary.HLS = h
			h.MP = &mediacore.MediaPipe{BufferDelay: 10_000_000}
			hlsSelectQuality(h, "hlsv:low")
			hlsCheckBWSwitch(&h.Primary)
			if !h.ManualQuality || h.Primary.Req != low {
				t.Fatalf("manual selection changed: manual=%v request=%p", h.ManualQuality, h.Primary.Req)
			}

			hlsSelectQuality(h, "hlsv:auto")
			if h.ManualQuality || h.Primary.Req != nil {
				t.Fatalf("Auto did not clear pin/request: manual=%v request=%p", h.ManualQuality, h.Primary.Req)
			}
			h.Primary.BWUpdated = 1
			hlsCheckBWSwitch(&h.Primary)
			if h.Primary.Req != tc.want {
				t.Fatalf("Auto request = %p, want %p", h.Primary.Req, tc.want)
			}
		})
	}
}

func TestHLSQualitySelectionLeavesAudioSelectionAlone(t *testing.T) {
	variant := &hlsVariant{Bitrate: 1_000_000}
	h := &hls{
		Primary:       hlsDemuxer{Current: &hlsVariant{Bitrate: 500_000}},
		QualityTracks: []*hlsQualityTrack{{Variant: variant, URL: "hlsv:1"}},
	}
	h.MP = &mediacore.MediaPipe{Audio: &mediacore.MediaQueue{}}
	e := &event.EventSelectTrack{ID: "hlsv:1", Manual: true}
	e.SetConcrete(e)
	e.Type = event.EVENT_SELECT_AUDIO_TRACK
	h.MP.Mutex.Lock()
	got := hlsEventCallback(h.MP, h, &mediacore.MediaEvent{Type: int(e.Type), Data: e})
	h.MP.Mutex.Unlock()
	if got != 0 {
		t.Fatalf("callback returned %d, want event queued for HLS worker", got)
	}
	if h.ManualQuality || h.Primary.Req != nil {
		t.Fatalf("callback changed quality before event dequeue: manual=%v req=%p", h.ManualQuality, h.Primary.Req)
	}
	hlsSelectQuality(h, e.ID)
	if !h.ManualQuality || h.Primary.Req != variant {
		t.Fatalf("quality selection not applied by HLS worker: manual=%v req=%p", h.ManualQuality, h.Primary.Req)
	}
	if h.MP.Audio.Stream != 0 || h.MP.PropAudioTrackCurrent != nil {
		t.Fatalf("quality selection changed audio track state: stream=%d", h.MP.Audio.Stream)
	}
}

func TestHLSReadPathFailuresReturnManualQualityToAuto(t *testing.T) {
	const (
		segment404  = "404"
		segmentBad  = "bad"
		segmentGood = "good"
	)

	goodSegment := make([]byte, 188*12)
	for offset := 0; offset < len(goodSegment); offset += 188 {
		goodSegment[offset] = 0x47
		goodSegment[offset+1] = 0x1f
		goodSegment[offset+2] = 0xff
		goodSegment[offset+3] = 0x10
	}
	badSegment := make([]byte, 2048)

	cases := []struct {
		name           string
		playlist       string
		playlistStatus int
		first, second  string
		wantPlaylist   int
		wantFirst      int
		wantSecond     int
	}{
		{
			name: "all segments 404",
			playlist: "#EXTM3U\n#EXT-X-TARGETDURATION:1\n" +
				"#EXTINF:1,\nfirst.ts\n#EXT-X-ENDLIST\n",
			first: segment404, wantPlaylist: 1, wantFirst: 3,
		},
		{
			name:           "playlist 404",
			playlistStatus: http.StatusNotFound, wantPlaylist: 3,
		},
		{
			name: "all segments 200 with garbage",
			playlist: "#EXTM3U\n#EXT-X-TARGETDURATION:1\n" +
				"#EXTINF:1,\nfirst.ts\n#EXT-X-ENDLIST\n",
			first: segmentBad, wantPlaylist: 1, wantFirst: 3,
		},
		{
			name: "first good, second 404",
			playlist: "#EXTM3U\n#EXT-X-TARGETDURATION:1\n" +
				"#EXTINF:1,\nfirst.ts\n#EXTINF:1,\nsecond.ts\n" +
				"#EXT-X-ENDLIST\n",
			first: segmentGood, second: segment404,
			wantPlaylist: 1, wantFirst: 3, wantSecond: 3,
		},
		{
			name: "first good, second garbage",
			playlist: "#EXTM3U\n#EXT-X-TARGETDURATION:1\n" +
				"#EXTINF:1,\nfirst.ts\n#EXTINF:1,\nsecond.ts\n" +
				"#EXT-X-ENDLIST\n",
			first: segmentGood, second: segmentBad,
			wantPlaylist: 1, wantFirst: 3, wantSecond: 3,
		},
	}

	pm := propcore.NewPropManager()
	ms := mediacore.MediaStart(pm)
	mp := mediacore.MpCreate(ms, pm, "hls-read-failures", mediacore.MPPrimaable)
	defer mediacore.MpDestroy(mp)
	fam := fileaccesscore.NewFileAccessManager(pm, nil)
	fam.RegisterProtocols()
	mp.FAM = fam

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var mu sync.Mutex
			requests := make(map[string]int)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodGet {
					mu.Lock()
					requests[r.URL.Path]++
					mu.Unlock()
				}

				switch r.URL.Path {
				case "/variant.m3u8":
					if tc.playlistStatus != 0 {
						w.WriteHeader(tc.playlistStatus)
						return
					}
					_, _ = w.Write([]byte(tc.playlist))
				case "/first.ts":
					switch tc.first {
					case segmentGood:
						_, _ = w.Write(goodSegment)
					case segmentBad:
						_, _ = w.Write(badSegment)
					default:
						http.NotFound(w, r)
					}
				case "/second.ts":
					switch tc.second {
					case segmentGood:
						_, _ = w.Write(goodSegment)
					case segmentBad:
						_, _ = w.Write(badSegment)
					default:
						http.NotFound(w, r)
					}
				default:
					http.NotFound(w, r)
				}
			}))
			defer server.Close()

			pinned := &hlsVariant{
				Name: "pinned", URL: server.URL + "/variant.m3u8",
				Bitrate: 1_000_000,
			}
			fallback := &hlsVariant{Name: "fallback", Bitrate: 500_000}
			h := &hls{
				MP: mp, ManualQuality: true, CurrentQuality: "hlsv:pinned",
				Primary: hlsDemuxer{
					Current:       pinned,
					Variants:      []*hlsVariant{pinned, fallback},
					SeekToSegment: mediacore.PTSUnset,
					Type:          "video",
				},
				QualityTracks: []*hlsQualityTrack{
					{URL: "hlsv:auto"},
					{URL: "hlsv:pinned", Variant: pinned},
				},
			}
			h.Primary.HLS = h
			pinned.Demuxer = &h.Primary
			defer hlsVariantClose(pinned)

			readCalls := 0
			for readCalls < 30 && h.ManualQuality {
				readCalls++
				_ = hlsTsDemuxerRead(&h.Primary)
				if readCalls == 1 &&
					(!h.ManualQuality || h.CurrentQuality != "hlsv:pinned" ||
						pinned.CorruptionsLast != 1 || h.Primary.Req != pinned) {
					t.Fatalf("quality left its pin after one read failure: manual=%v quality=%q failures=%d req=%p",
						h.ManualQuality, h.CurrentQuality, pinned.CorruptionsLast,
						h.Primary.Req)
				}
			}

			if readCalls != 3 {
				t.Fatalf("read calls before Auto = %d, want 3", readCalls)
			}
			if h.ManualQuality || h.CurrentQuality != "hlsv:auto" ||
				pinned.CorruptionsLast != 3 || h.Primary.Req != fallback {
				t.Fatalf("after read failures: manual=%v quality=%q failures=%d req=%p, want Auto and fallback %p",
					h.ManualQuality, h.CurrentQuality, pinned.CorruptionsLast,
					h.Primary.Req, fallback)
			}
			mu.Lock()
			defer mu.Unlock()
			if got := requests["/variant.m3u8"]; got != tc.wantPlaylist {
				t.Errorf("playlist requests = %d, want %d", got, tc.wantPlaylist)
			}
			if got := requests["/first.ts"]; tc.first == segmentGood {
				if got < tc.wantFirst {
					t.Errorf("good first-segment requests = %d, want at least %d", got, tc.wantFirst)
				}
			} else if got != tc.wantFirst {
				t.Errorf("first-segment requests = %d, want %d", got, tc.wantFirst)
			}
			if got := requests["/second.ts"]; got != tc.wantSecond {
				t.Errorf("second-segment requests = %d, want %d", got, tc.wantSecond)
			}
		})
	}
}

func TestHLSRemovedQualityIsIgnored(t *testing.T) {
	current := &hlsVariant{Bitrate: 400_000, DemuxerPrivate: &tsDemuxer{}}
	pending := &hlsVariant{Bitrate: 500_000}
	h := &hls{
		CurrentQuality: "hlsv:auto",
		Primary:        hlsDemuxer{Current: current, Req: pending, Mb: mrefDIS},
	}
	hlsSelectQuality(h, "hlsv:gone")
	if h.ManualQuality || h.Primary.Req != pending ||
		h.Primary.Mb != mrefDIS || h.CurrentQuality != "hlsv:auto" {
		t.Fatalf("unknown quality changed state: manual=%v req=%p mb=%#v selected=%q",
			h.ManualQuality, h.Primary.Req, h.Primary.Mb, h.CurrentQuality)
	}
}
func TestHLSSelectionPreservesReopenRequests(t *testing.T) {
	other := &hlsVariant{Bitrate: 500_000}
	for _, tc := range []struct {
		name        string
		url         string
		request     *hlsVariant
		requestSelf bool
		open        bool
		want        *hlsVariant
		wantSelf    bool
	}{
		{name: "bad variant then Auto", url: "hlsv:auto", requestSelf: true, wantSelf: true},
		{name: "bad variant then same variant", url: "hlsv:1", requestSelf: true, wantSelf: true},
		{name: "audio resync then Auto", url: "hlsv:auto", requestSelf: true, open: true, wantSelf: true},
		{name: "other variant while current open then Auto", url: "hlsv:auto", request: other, open: true},
		{name: "Auto with closed current keeps other request", url: "hlsv:auto", request: other, want: other},
		{name: "same variant with closed current requests it", url: "hlsv:1", wantSelf: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			current := &hlsVariant{Bitrate: 1_000_000}
			if tc.open {
				current.DemuxerPrivate = &tsDemuxer{}
			}
			request := tc.request
			if tc.requestSelf {
				request = current
			}
			want := tc.want
			if tc.wantSelf {
				want = current
			}
			h := &hls{
				Primary:       hlsDemuxer{Current: current, Req: request},
				QualityTracks: []*hlsQualityTrack{{Variant: current, URL: "hlsv:1"}},
			}
			hlsSelectQuality(h, tc.url)
			if h.Primary.Req != want {
				t.Fatalf("request = %p, want %p", h.Primary.Req, want)
			}
		})
	}
}

func TestHLSManualPickResetsVariantFailureCount(t *testing.T) {
	variant := &hlsVariant{Bitrate: 1_000_000, CorruptionsLast: 2}
	h := &hls{
		Primary:       hlsDemuxer{Current: &hlsVariant{}},
		QualityTracks: []*hlsQualityTrack{{Variant: variant, URL: "hlsv:1"}},
	}
	hlsSelectQuality(h, "hlsv:1")
	if variant.CorruptionsLast != 0 {
		t.Fatalf("manual pick preserved %d recent failures, want reset", variant.CorruptionsLast)
	}
}

func TestHLSQualityTitleWithoutBitrate(t *testing.T) {
	if got := hlsQualityTitle(&hlsVariant{Width: 1280, Height: 720}); got != "1280x720" {
		t.Fatalf("size-only title = %q, want 1280x720", got)
	}
	if got := hlsVariantFormat(&hlsVariant{}); got != "HLS" {
		t.Fatalf("empty title format = %q, want HLS", got)
	}
}

func TestHLSQualitySelectionCancelsPendingWithoutFreeingBuffer(t *testing.T) {
	current := &hlsVariant{Bitrate: 1_000_000, DemuxerPrivate: &tsDemuxer{}}
	other := &hlsVariant{Bitrate: 500_000}
	mp := &mediacore.MediaPipe{MbPool: &mediacore.MediaBufPool{}}
	mb := mediacore.MediaBufAllocUnlocked(mp, 8)
	mb.Data[0] = 42
	h := &hls{
		MP: mp, Primary: hlsDemuxer{Current: current, Req: other, Mb: mbRef{mb: mb}},
		QualityTracks: []*hlsQualityTrack{{Variant: current, URL: "hlsv:1"}},
	}
	hlsSelectQuality(h, "hlsv:auto")
	if h.ManualQuality || h.Primary.Req != nil || h.Primary.Mb.mb != mb || mb.Data[0] != 42 {
		t.Fatalf("Auto changed request/buffer: manual=%v req=%p mb=%p data=%v",
			h.ManualQuality, h.Primary.Req, h.Primary.Mb.mb, mb.Data)
	}
	hlsFreeMbp(mp, &h.Primary.Mb)
}

func TestHLSPinnedAudioSwitchRequestsResyncOnlyWhenNoPickWaits(t *testing.T) {
	for _, tc := range []struct {
		name        string
		manual      bool
		request     *hlsVariant
		wantRequest bool
	}{
		{name: "pinned no waiting request", manual: true, wantRequest: true},
		{name: "pinned waiting pick", manual: true, request: &hlsVariant{}, wantRequest: true},
		{name: "automatic", wantRequest: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			current := &hlsVariant{Bitrate: 1_000_000}
			h := &hls{
				ManualQuality: tc.manual,
				Primary:       hlsDemuxer{Current: current, Req: tc.request},
				Audio:         hlsDemuxer{Current: &hlsVariant{}, PendingStream: 1},
				MP:            &mediacore.MediaPipe{Audio: &mediacore.MediaQueue{}},
			}
			h.Audio.HLS = h
			hlsDemuxerGetAudio(h)
			if tc.request != nil && h.Primary.Req != tc.request {
				t.Fatalf("pending pick replaced: got %p, want %p", h.Primary.Req, tc.request)
			}
			if tc.wantRequest && tc.request == nil && h.Primary.Req != current {
				t.Fatalf("resync request = %p, want current %p", h.Primary.Req, current)
			}
		})
	}
}

func TestHLSSelectingCurrentQualityPinsWithoutFreeingBuffer(t *testing.T) {
	current := &hlsVariant{Bitrate: 1_000_000, DemuxerPrivate: &tsDemuxer{}}
	mp := &mediacore.MediaPipe{MbPool: &mediacore.MediaBufPool{}}
	mb := mediacore.MediaBufAllocUnlocked(mp, 8)
	mb.Data[0] = 42
	h := &hls{
		MP: mp, Primary: hlsDemuxer{Current: current, Mb: mbRef{mb: mb}},
		QualityTracks: []*hlsQualityTrack{{Variant: current, URL: "hlsv:1"}},
	}
	hlsSelectQuality(h, "hlsv:1")
	if !h.ManualQuality || h.Primary.Req != nil || h.Primary.Mb.mb != mb || mb.Data[0] != 42 {
		t.Fatalf("same quality changed request/buffer: manual=%v req=%p mb=%p data=%v",
			h.ManualQuality, h.Primary.Req, h.Primary.Mb.mb, mb.Data)
	}
	hlsFreeMbp(mp, &h.Primary.Mb)
}

func TestHLSQualitySelectionFreesHeldBufferButKeepsDiscontinuity(t *testing.T) {
	current := &hlsVariant{Bitrate: 1_000_000, DemuxerPrivate: &tsDemuxer{}}
	next := &hlsVariant{Bitrate: 500_000}
	mp := &mediacore.MediaPipe{MbPool: &mediacore.MediaBufPool{}}
	mb := mediacore.MediaBufAllocUnlocked(mp, 8)
	mb.Data[0] = 42
	h := &hls{
		MP: mp, Primary: hlsDemuxer{Current: current, Mb: mbRef{mb: mb}},
		QualityTracks: []*hlsQualityTrack{{Variant: next, URL: "hlsv:2"}},
	}
	hlsSelectQuality(h, "hlsv:2")
	if h.Primary.Mb.mb != nil || h.Primary.Mb.code != 0 || mb.Data != nil {
		t.Fatalf("quality pick retained held buffer: mb=%p code=%d data=%v",
			h.Primary.Mb.mb, h.Primary.Mb.code, mb.Data)
	}

	h.Primary.Mb = mrefEOF
	hlsSelectQuality(h, "hlsv:2")
	if h.Primary.Mb != (mbRef{}) || h.Primary.Req != next {
		t.Fatalf("quality pick did not clear held EOF: mb=%#v req=%p", h.Primary.Mb, h.Primary.Req)
	}
	h.Primary.Mb = mrefDIS
	hlsSelectQuality(h, "hlsv:2")
	if h.Primary.Mb != mrefDIS || h.Primary.Req != next {
		t.Fatalf("quality pick lost held discontinuity: mb=%#v req=%p", h.Primary.Mb, h.Primary.Req)
	}
}

func TestHLSQualityTitleAndFormat(t *testing.T) {
	if got := hlsQualityTitle(&hlsVariant{Width: 640, Height: 360, Bitrate: 640_000}); got != "640x360, 640 kb/s" {
		t.Fatalf("quality title = %q", got)
	}
	if got := hlsQualityTitle(&hlsVariant{Bitrate: 640_000}); got != "640 kb/s" {
		t.Fatalf("no-resolution quality title = %q", got)
	}
	if got := hlsVariantFormat(&hlsVariant{Width: 1920, Height: 1080, Bitrate: 1_924_000}); got != "HLS 1920x1080, 1924 kb/s" {
		t.Fatalf("format = %q", got)
	}
}
func TestHLSQualitySelectionUpdatesMarker(t *testing.T) {
	pm := propcore.NewPropManager()
	root := pm.CreateRoot("root")
	auto := pm.CreateRoot("auto")
	low := pm.CreateRoot("low")
	pm.CreateEx(auto, "hlsvSelected", nil, false, false).SetInt(1)
	pm.CreateEx(low, "hlsvSelected", nil, false, false).SetInt(0)
	current := &hlsVariant{Bitrate: 1_000_000}
	picked := &hlsVariant{Bitrate: 500_000}
	h := &hls{
		MP:      &mediacore.MediaPipe{PropRoot: root},
		Primary: hlsDemuxer{Current: current},
		QualityTracks: []*hlsQualityTrack{
			{URL: "hlsv:auto", Trackprop: auto},
			{URL: "hlsv:low", Variant: picked, Trackprop: low},
		},
	}
	hlsSelectQuality(h, "hlsv:low")
	if auto.GetChild("hlsvSelected").GetInt() != 0 ||
		low.GetChild("hlsvSelected").GetInt() != 1 {
		t.Fatal("manual quality marker did not move to the selected variant")
	}
	hlsSelectQuality(h, "hlsv:auto")
	if auto.GetChild("hlsvSelected").GetInt() != 1 ||
		low.GetChild("hlsvSelected").GetInt() != 0 {
		t.Fatal("Auto marker did not move back to Auto")
	}
}
func TestHLSVariantOpenPublishesResolutionInMetadataFormat(t *testing.T) {
	pm := propcore.NewPropManager()
	root := pm.CreateRoot("root")
	metadata := pm.CreateRoot("metadata")
	h := &hls{MP: &mediacore.MediaPipe{PropRoot: root, PropMetadata: metadata}}
	h.Primary.HLS = h
	hv := &hlsVariant{
		Demuxer: &h.Primary, Width: 1920, Height: 1080, Bitrate: 1_924_000,
	}
	hlsVariantOpen(hv)
	if got := metadata.GetChild("format").GetString(); got != "HLS 1920x1080, 1924 kb/s" {
		t.Fatalf("metadata format = %q", got)
	}
}

func TestHLSPlayExtm3uProcessesQueuedQualityAndFreesPublishedTracks(t *testing.T) {
	var mu sync.Mutex
	requests := map[string]int{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		requests[r.URL.Path]++
		mu.Unlock()
		switch r.URL.Path {
		case "/v1.m3u8", "/v2.m3u8":
			_, _ = w.Write([]byte("#EXTM3U\n#EXT-X-TARGETDURATION:1\n#EXTINF:1,\nmissing.ts\n#EXT-X-ENDLIST\n"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	pm := propcore.NewPropManager()
	ms := mediacore.MediaStart(pm)
	mp := mediacore.MpCreate(ms, pm, "hls-quality-test", mediacore.MPPrimaable)
	defer mediacore.MpDestroy(mp)
	fam := fileaccesscore.NewFileAccessManager(pm, nil)
	fam.RegisterProtocols()
	mp.FAM = fam
	mm := metadata.NewMetadataManager(pm, nil)
	var added int
	var qualityProps []*propcore.Prop
	sub := mp.PropAudioTracks.Subscribe(func(_ any, typ propcore.EventType, args ...any) {
		if len(args) == 0 {
			return
		}
		prop, ok := args[0].(*propcore.Prop)
		if !ok {
			return
		}
		switch typ {
		case propcore.EventAddChild:
			urlProp := prop.GetChild("url")
			if urlProp != nil && strings.HasPrefix(urlProp.GetString(), "hlsv:") {
				qualityProps = append(qualityProps, prop)
				added++
			}
		}
	}, nil, propcore.SubFlagInternal|propcore.SubNoInitialUpdate)
	defer pm.Unsubscribe(sub)
	master := []byte("#EXTM3U\n#EXT-X-STREAM-INF:BANDWIDTH=500000,RESOLUTION=640x360\n" +
		server.URL + "/v1.m3u8\n#EXT-X-STREAM-INF:BANDWIDTH=1000000,RESOLUTION=1280x720\n" +
		server.URL + "/v2.m3u8\n")
	pick := &event.EventSelectTrack{ID: "hlsv:2", Manual: true}
	pick.SetConcrete(pick)
	pick.Type = event.EVENT_SELECT_AUDIO_TRACK
	mediacore.MpEnqueueEvent(mp, &mediacore.MediaEvent{Type: int(pick.Type), Data: pick})
	exit := &event.Event{Type: event.EVENT_EXIT}
	mediacore.MpEnqueueEvent(mp, &mediacore.MediaEvent{
		Type: int(event.EVENT_EXIT), Data: exit,
	})

	result, err := hlsPlayExtm3u(nil, mm, master, server.URL+"/master.m3u8", mp,
		nil, nil, &backendcore.VideoArgs{
			Flags:        backendcore.BackendVideoNoSubtitleScan,
			CanonicalURL: "test-hls-quality",
		}, nil, nil)
	if err != nil {
		t.Fatalf("hlsPlayExtm3u returned error: %v", err)
	}
	exitResult, ok := result.(*mediacore.MediaEvent)
	if !ok || exitResult.Type != int(event.EVENT_EXIT) {
		t.Fatalf("play result = %#v, want exit event", result)
	}
	if added < 3 {
		t.Fatalf("published %d HLS quality tracks, want Auto and two variants", added)
	}

	controlProp := mediacore.MpAddTrackR(pm, mp.PropAudioTracks,
		"control", "audio:control", "", "", "", "", nil, 0, 0)
	defer pm.RefDec(controlProp)
	for _, prop := range qualityProps {
		if got, control := prop.GetRefCount(), controlProp.GetRefCount(); got != control+2 {
			t.Fatalf("quality track caller ref not released: quality=%d control=%d", got, control)
		}
	}

	playMP := mediacore.MpCreate(ms, pm, "hls-quality-event-test", mediacore.MPPrimaable)
	defer mediacore.MpDestroy(playMP)
	current := &hlsVariant{Name: "low"}
	next := &hlsVariant{Name: "high"}
	h := &hls{
		MP: playMP, mm: mm,
		Primary: hlsDemuxer{
			Current: current, Variants: []*hlsVariant{current, next},
			Mb: mrefEOF,
		},
		Audio:         hlsDemuxer{Mb: mrefEOF},
		QualityTracks: []*hlsQualityTrack{{Variant: next, URL: "hlsv:2"}},
	}
	h.Primary.HLS = h
	h.Audio.HLS = h
	pick.SetConcrete(pick)
	mediacore.MpEnqueueEvent(playMP, &mediacore.MediaEvent{Type: int(pick.Type), Data: pick})
	mediacore.MpEnqueueEvent(playMP, &mediacore.MediaEvent{
		Type: int(event.EVENT_EXIT), Data: &event.Event{Type: event.EVENT_EXIT},
	})
	_, _ = hlsPlay(h, playMP, &backendcore.VideoArgs{
		Flags:        backendcore.BackendVideoNoSubtitleScan,
		CanonicalURL: "test-hls-quality-event",
	})
	if h.CurrentQuality != "hlsv:2" || !h.ManualQuality {
		t.Fatalf("hlsPlay did not apply queued pick: quality=%q manual=%v",
			h.CurrentQuality, h.ManualQuality)
	}
}

func TestHLSFreeQualityTracksClearsPublishedState(t *testing.T) {
	pm := propcore.NewPropManager()
	root := pm.CreateRoot("root")
	tracks := pm.CreateRoot("audiostreams")
	h := &hls{
		MP: &mediacore.MediaPipe{PropRoot: root, PropAudioTracks: tracks},
		Primary: hlsDemuxer{Variants: []*hlsVariant{
			{Width: 640, Height: 360, Bitrate: 640_000},
			{Width: 1280, Height: 720, Bitrate: 1_000_000},
		}},
	}
	hlsPublishQualities(h)
	if len(h.QualityTracks) == 0 {
		t.Fatal("quality publication returned no tracks")
	}
	hlsFreeQualityTracks(h)
	if h.QualityTracks != nil {
		t.Fatalf("quality tracks not released: %#v", h.QualityTracks)
	}
}
func TestHLSAudioSwitchDoesNotReplacePendingQuality(t *testing.T) {
	current := &hlsVariant{Bitrate: 1_000_000}
	picked := &hlsVariant{Bitrate: 500_000}
	h := &hls{
		ManualQuality: true,
		Primary:       hlsDemuxer{Current: current, Req: picked},
		Audio:         hlsDemuxer{Current: &hlsVariant{}, PendingStream: 1},
		MP:            &mediacore.MediaPipe{Audio: &mediacore.MediaQueue{}},
	}
	h.Audio.HLS = h
	hlsDemuxerGetAudio(h)
	if h.Primary.Req != picked {
		t.Fatalf("audio switch replaced pending quality request with %p", h.Primary.Req)
	}
}

func TestHLSAutomaticSwitchBufferAndTimeGates(t *testing.T) {
	low := &hlsVariant{Bitrate: 400_000}
	high := &hlsVariant{Bitrate: 1_000_000}
	for _, tc := range []struct {
		name       string
		buffer     int64
		lastSwitch int64
		want       *hlsVariant
	}{
		{name: "buffer below ten seconds", buffer: 9_999_999},
		{name: "buffer at ten seconds", buffer: 10_000_000, want: high},
		{name: "one second gate", buffer: 10_000_000, lastSwitch: 1, want: nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := &hls{}
			h.Primary = hlsDemuxer{
				HLS: h, Current: low, Variants: []*hlsVariant{high, low},
				BW: high.Bitrate + 1, BWUpdated: 1, LastSwitch: arch.GetTS(),
			}
			h.MP = &mediacore.MediaPipe{BufferDelay: tc.buffer}
			if tc.lastSwitch != 0 {
				h.Primary.LastSwitch = arch.GetTS()
			} else {
				h.Primary.LastSwitch = 0
			}
			hlsCheckBWSwitch(&h.Primary)
			if h.Primary.Req != tc.want {
				t.Fatalf("request = %p, want %p", h.Primary.Req, tc.want)
			}
		})
	}
}
