package core

import (
	"testing"

	"github.com/czz/movian-go/internal/event"
	propcore "github.com/czz/movian-go/internal/prop"
)

func TestAudioTrackManagerDoesNotSuggestHLSQuality(t *testing.T) {
	quality := &mediaTrack{url: "hlsv:1", autosel: 0}
	mtm := &MediaTrackMgr{
		mtype:        MediaTrackManagerAudio,
		tracks:       []*mediaTrack{quality},
		sortedTracks: []*mediaTrack{quality},
	}

	mtm.mtmSuggest()
	if mtm.suggestedTrack != nil {
		t.Fatalf("automatic selection suggested %q", mtm.suggestedTrack.url)
	}
}

func TestAudioTrackManagerIgnoresHLSQualitySelection(t *testing.T) {
	mp := &MediaPipe{Audio: &MediaQueue{}}
	mp.Audio.Stream = 7
	mtm := &MediaTrackMgr{mp: mp, mtype: MediaTrackManagerAudio}

	if got := mtm.selectTrackLocked("hlsv:2", true); got != 0 {
		t.Fatalf("selectTrackLocked returned %d, want event to continue to HLS", got)
	}
	if mp.Audio.Stream != 7 {
		t.Fatalf("audio stream changed to %d", mp.Audio.Stream)
	}
	if mtm.userSet {
		t.Fatal("quality choice marked the audio track as user-selected")
	}
}

func TestAudioNextTrackSkipsHLSQualities(t *testing.T) {
	pm := propcore.NewPropManager()
	root := pm.CreateRoot("root")
	tracks := []*mediaTrack{
		{url: "hlsv:1", root: pm.CreateRoot("quality"), sortedNode: root},
		{url: "hls:1", root: pm.CreateRoot("audio1"), sortedNode: root},
		{url: "hls:2", root: pm.CreateRoot("audio2"), sortedNode: root},
	}
	mp := &MediaPipe{PropRoot: root, PropAudioTracks: pm.CreateRoot("audiostreams"), Audio: &MediaQueue{}}
	mtm := &MediaTrackMgr{mp: mp, mtype: MediaTrackManagerAudio, sortedNodes: root, sortedTracks: tracks, current: tracks[1]}
	mp.AudioTrackMgr = mtm

	MpTrackMgrNextTrack(mtm)
	if mtm.current != tracks[2] {
		t.Fatalf("next track = %q, want second audio track", mtm.current.url)
	}
	MpTrackMgrNextTrack(mtm)
	if mtm.current != tracks[1] {
		t.Fatalf("wrapped track = %q, want first audio track", mtm.current.url)
	}
	if len(mp.EventQueue) != 1 {
		t.Fatalf("queued %d audio events, want latest selection only", len(mp.EventQueue))
	}
	if got := event.ConcreteOf(mp.EventQueue[0].Data).(*event.EventSelectTrack).ID; got != "hls:1" {
		t.Fatalf("queued track = %q, want first audio track", got)
	}
}
func TestAudioNextTrackUsesSortedOrderWithoutCurrentTrack(t *testing.T) {
	pm := propcore.NewPropManager()
	root := pm.CreateRoot("root")
	worse := &mediaTrack{url: "libav:1", root: pm.CreateRoot("worse"), sortedNode: root}
	better := &mediaTrack{url: "libav:2", root: pm.CreateRoot("better"), sortedNode: root}
	mp := &MediaPipe{PropRoot: root, PropAudioTracks: pm.CreateRoot("audiostreams"), Audio: &MediaQueue{}}
	mtm := &MediaTrackMgr{
		mp: mp, mtype: MediaTrackManagerAudio, tracks: []*mediaTrack{worse, better},
		sortedTracks: []*mediaTrack{better, worse},
	}
	mp.AudioTrackMgr = mtm
	MpTrackMgrNextTrack(mtm)
	if mtm.current != better {
		t.Fatalf("first next track = %q, want sorted best %q", mtm.current.url, better.url)
	}

	fallbackMP := &MediaPipe{PropRoot: root, PropAudioTracks: pm.CreateRoot("fallback-audio"), Audio: &MediaQueue{}}
	fallback := &MediaTrackMgr{
		mp: fallbackMP, mtype: MediaTrackManagerAudio, tracks: []*mediaTrack{worse, better},
	}
	fallbackMP.AudioTrackMgr = fallback
	MpTrackMgrNextTrack(fallback)
	if fallback.current != worse {
		t.Fatalf("empty sorted-list fallback = %q, want first track %q", fallback.current.url, worse.url)
	}
}

func TestAudioSelectionQueueKeepsQualityAndAudioPicks(t *testing.T) {
	for _, ids := range [][]string{{"hlsv:1", "hls:2"}, {"hls:2", "hlsv:1"}} {
		mp := &MediaPipe{Audio: &MediaQueue{}}
		mtm := &MediaTrackMgr{mp: mp, mtype: MediaTrackManagerAudio}
		mp.AudioTrackMgr = mtm
		for _, id := range ids {
			e := &event.EventSelectTrack{ID: id, Manual: true}
			e.SetConcrete(e)
			e.Type = event.EVENT_SELECT_AUDIO_TRACK
			MpEnqueueEventLocked(mp, &MediaEvent{Type: int(e.Type), Data: e})
		}
		if len(mp.EventQueue) != 2 {
			t.Fatalf("queue after %v has %d events, want 2", ids, len(mp.EventQueue))
		}
	}
}
