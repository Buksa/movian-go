package hls

import (
	"slices"
	"testing"
	"time"

	backendcore "github.com/czz/movian-go/internal/backend/core"
	"github.com/czz/movian-go/internal/callout"
	"github.com/czz/movian-go/internal/db/kvstore"
	"github.com/czz/movian-go/internal/event"
	fileaccesscore "github.com/czz/movian-go/internal/fileaccess"
	mc "github.com/czz/movian-go/internal/media/core"
	"github.com/czz/movian-go/internal/metadata"
	"github.com/czz/movian-go/internal/notifications"
	"github.com/czz/movian-go/internal/trace"
)

// Exit closes the resume dialog on the HLS player and reaches the loop behind
// it. Stop, eject and a jump do not: hlsEventCallback keeps them, as C does.
func TestExitClosesHLSResumeDialog(t *testing.T) {
	ev := func(typ event.EventType, actions ...event.ActionType) *mc.MediaEvent {
		return &mc.MediaEvent{Type: int(typ), Data: &event.Event{Type: typ, Actions: actions}}
	}
	for name, before := range map[string][]*mc.MediaEvent{
		"exit": nil,
		"stop, eject and jump first": {
			ev(event.EVENT_ACTION_VECTOR, event.ACTION_STOP),
			ev(event.EVENT_ACTION_VECTOR, event.ACTION_EJECT),
			ev(event.EVENT_PLAYQUEUE_JUMP)},
	} {
		t.Run(name, func(t *testing.T) {
			testHLSResumeDialog(t, before, ev(event.EVENT_EXIT))
		})
	}
}

func testHLSResumeDialog(t *testing.T, before []*mc.MediaEvent, exit *mc.MediaEvent) {
	const url, saved = "http://hls.test/master.m3u8", 10000
	r := newAudioFailureRig(t, func(string, int) bool { return false })
	pm := r.mp.PropRoot.Manager()
	fam := fileaccesscore.NewFileAccessManager(pm, nil)
	fam.RegisterProtocols()
	dir := t.TempDir()
	cs := callout.NewCalloutSystem(pm)
	kvs := kvstore.NewKVStore(dir, dir, cs, fam)
	t.Cleanup(kvs.Fini)
	t.Cleanup(cs.Fini) // first: no deferred flush while the store closes
	mm := metadata.NewMetadataManager(pm,
		notifications.NewNotificationManager(pm, nil, nil, nil))
	mm.SetKVStore(kvs)
	mm.PlayInfoSetRestartPos(url, saved, false)
	r.h.mm, r.h.ts = mm, trace.NewTraceSystem(pm)

	done := make(chan error, 1)
	go func() {
		e, err := hlsPlay(r.h, r.mp, &backendcore.VideoArgs{CanonicalURL: url,
			ResumeMode: backendcore.VideoResumeAsk,
			Flags:      backendcore.BackendVideoNoAudio | backendcore.BackendVideoNoSubtitleScan})
		if e != nil {
			t.Errorf("result = %v, want none", e)
		}
		done <- err
	}()
	popups := func() int {
		if p := pm.GetGlobal().ResolvePath([]string{"popups"}, true); p != nil {
			return len(p.GetChildren())
		}
		return 0
	}
	for end := time.Now().Add(10 * time.Second); popups() == 0; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("no resume dialog")
		}
	}
	for _, e := range before {
		mc.MpEnqueueEvent(r.mp, e)
	}
	time.Sleep(50 * time.Millisecond) // time for a dialog told to close
	if n := popups(); n != 1 {
		t.Fatalf("%d dialogs, want the question still asked", n)
	}
	mc.MpEnqueueEvent(r.mp, exit)
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("player still waits")
	}
	var got []*mc.MediaEvent
	for e := mc.MpDequeueEventDeadline(r.mp, 0); e != nil; e = mc.MpDequeueEventDeadline(r.mp, 0) {
		got = append(got, e)
	}
	if !slices.Equal(got, []*mc.MediaEvent{exit}) {
		t.Errorf("player loop gets %v, want the exit", got)
	}
	if n := popups(); n != 0 {
		t.Fatalf("%d dialogs left on screen", n)
	}
	if pos, _ := mm.PlayInfoGetRestartPos(url, "", backendcore.VideoResumeYes, nil); pos != saved {
		t.Fatalf("saved position = %d, want %d", pos, saved)
	}
}
