package core

import (
	"encoding/binary"
	"slices"
	"testing"
	"testing/fstest"
	"time"

	"github.com/czz/movian-go/internal/callout"
	"github.com/czz/movian-go/internal/db/kvstore"
	"github.com/czz/movian-go/internal/event"
	fileaccesscore "github.com/czz/movian-go/internal/fileaccess"
	"github.com/czz/movian-go/internal/htsmsg"
	"github.com/czz/movian-go/internal/libav"
	mediacore "github.com/czz/movian-go/internal/media/core"
	"github.com/czz/movian-go/internal/metadata"
	"github.com/czz/movian-go/internal/notifications"
	propcore "github.com/czz/movian-go/internal/prop"
	videopkg "github.com/czz/movian-go/internal/video"
)

// silentWAV is a seekable file of 8 kHz mono silence.
func silentWAV(seconds int) []byte {
	n := 8000 * seconds
	le := binary.LittleEndian
	b := append([]byte("RIFF"), le.AppendUint32(nil, uint32(36+n))...)
	b = append(b, "WAVEfmt "...)
	b = le.AppendUint32(b, 16)
	b = le.AppendUint16(b, 1) // PCM
	b = le.AppendUint16(b, 1) // mono
	b = le.AppendUint32(b, 8000)
	b = le.AppendUint32(b, 8000)
	b = le.AppendUint16(b, 1)
	b = le.AppendUint16(b, 8)
	b = append(b, "data"...)
	b = le.AppendUint32(b, uint32(n))
	data := make([]byte, n)
	for i := range data {
		data[i] = 128
	}
	return append(b, data...)
}

func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(10 * time.Second); !ok(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("timed out waiting for " + what)
		}
	}
}

// The player thread asks "resume?" and waits. Whatever ends the play has to
// close that dialog, or the thread keeps its decoder and audio output for ever.
func TestResumeDialogAndThePlayerThread(t *testing.T) {
	const url, saved = "bundle://resume-test/a.wav", 10000
	// other tests here expect the global left as it was
	prev := libav.GetGlobalLibAVSystem()
	t.Cleanup(func() { libav.SetGlobalLibAVSystem(prev) })
	libav.SetGlobalLibAVSystem(libav.NewLibAVSystem())
	pm := propcore.NewPropManager()
	em := event.NewEventManager(pm)
	action := func(a event.ActionType) *mediacore.MediaEvent {
		e := em.CreateAction(a)
		return &mediacore.MediaEvent{Type: int(e.Type), Data: e}
	}
	exit := func() *mediacore.MediaEvent {
		return &mediacore.MediaEvent{Type: int(event.EVENT_EXIT),
			Data: &event.Event{Type: event.EVENT_EXIT}}
	}
	play := func() *mediacore.MediaEvent {
		e := em.CreatePlayURLArgs(&event.EventPlayURLArgs{URL: url, NoAudio: true})
		return &mediacore.MediaEvent{Type: int(e.Type), Data: e}
	}
	popups := func() []*propcore.Prop {
		p := pm.GetGlobal().ResolvePath([]string{"popups"}, true)
		if p == nil {
			return nil
		}
		return p.GetChildren()
	}

	bs := NewBackendSystem(pm, nil, nil, nil)
	fam := fileaccesscore.NewFileAccessManager(pm, nil)
	fam.RegisterProtocols()
	bs.SetFileAccessManager(fam)
	bs.registerFileaccessBackend()
	bs.mediaSys.VS.PlayedThreshold = 90 // the setting's default; 0 counts any stop as played
	if err := fam.GetBundleManager().BundleRegisterFS("resume-test", ".",
		fstest.MapFS{"a.wav": &fstest.MapFile{Data: silentWAV(60)}}); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	cs := callout.NewCalloutSystem(pm)
	kvs := kvstore.NewKVStore(dir, dir, cs, fam)
	t.Cleanup(kvs.Fini)
	t.Cleanup(cs.Fini) // first: no deferred flush while the store closes
	mm := metadata.NewMetadataManager(pm,
		notifications.NewNotificationManager(pm, nil, nil, nil))
	mm.SetKVStore(kvs)
	mm.SetFAM(fam)
	bs.SetMetadataManager(mm)
	bs.SetVideoSettings(func() (int, int) { return VideoResumeAsk, 0 })

	run := func(t *testing.T, before ...*mediacore.MediaEvent) (*mediacore.MediaPipe, chan struct{}) {
		mm.PlayInfoSetRestartPos(url, saved, false)
		mp := mediacore.MpCreate(bs.mediaSys, pm, "test", mediacore.MPVideo)
		mediacore.MpEnqueueEvent(mp, play())
		for _, e := range before {
			mediacore.MpEnqueueEvent(mp, e)
		}
		mediacore.MpRetain(mp)
		done := make(chan struct{})
		go func() {
			defer close(done)
			videoPlayerIdle(mp, bs, pm)
		}()
		return mp, done
	}
	ended := func(t *testing.T, done chan struct{}) {
		t.Helper()
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			t.Fatal("player thread still waits")
		}
		if n := len(popups()); n != 0 {
			t.Fatalf("%d dialogs left on screen", n)
		}
		// mm reads back what "resume yes" would seek to
		if pos, _ := mm.PlayInfoGetRestartPos(url, "", VideoResumeYes, nil); pos != saved {
			t.Fatalf("saved position = %d, want %d", pos, saved)
		}
	}
	dialog := func(t *testing.T, not *propcore.Prop) (d *propcore.Prop) {
		t.Helper()
		waitFor(t, "the resume dialog", func() bool {
			c := popups()
			if len(c) != 1 || c[0] == not || c[0].GetChild("eventSink") == nil {
				return false
			}
			d = c[0]
			return true
		})
		return d
	}

	t.Run("exit", func(t *testing.T) {
		mp, done := run(t)
		dialog(t, nil)
		mediacore.MpEnqueueEvent(mp, exit())
		ended(t, done)
	})

	t.Run("exit already queued", func(t *testing.T) {
		_, done := run(t, exit())
		ended(t, done)
	})

	// A second play replaces the first dialog with its own; the exit behind
	// it is not lost.
	t.Run("next play", func(t *testing.T) {
		mp, done := run(t)
		first := dialog(t, nil)
		mediacore.MpEnqueueEvent(mp, play())
		dialog(t, first)
		mediacore.MpEnqueueEvent(mp, exit())
		ended(t, done)
	})

	// staysOpen gives a dialog that was told to close the time to leave.
	staysOpen := func(t *testing.T) {
		t.Helper()
		time.Sleep(50 * time.Millisecond)
		if n := len(popups()); n != 1 {
			t.Fatalf("%d dialogs, want the question still asked", n)
		}
	}

	// The skip closes the second play at its dialog: no event, no error.
	t.Run("an old error does not come back", func(t *testing.T) {
		mp, done := run(t)
		dialog(t, nil)
		errText := func() string { return mp.PropRoot.GetChild("error").GetString() }
		mm.PlayInfoSetRestartPos(url, saved, false)
		missing := em.CreatePlayURLArgs(&event.EventPlayURLArgs{
			URL: "bundle://resume-test/missing.wav", NoAudio: true})
		mediacore.MpEnqueueEvent(mp, &mediacore.MediaEvent{Type: int(missing.Type), Data: missing})
		waitFor(t, "the failure", func() bool { return errText() != "" })
		mediacore.MpEnqueueEvent(mp, play())
		dialog(t, nil)
		mediacore.MpEnqueueEvent(mp, action(event.ACTION_SKIP_FORWARD))
		// the skip finds no next item once the aborted play has returned
		waitFor(t, "the skip", func() bool { return mp.PropPlayStatus.GetString() == "stop" })
		if s := errText(); s != "" {
			t.Fatalf("error shown: %q", s)
		}
		mediacore.MpEnqueueEvent(mp, exit())
		ended(t, done)
	})

	// The file player as the player loop calls it: what it returns and what it
	// leaves in the queue is what that loop gets.
	type played struct {
		e   any
		err error
	}
	playFile := func(t *testing.T) (*mediacore.MediaPipe, chan played) {
		mm.PlayInfoSetRestartPos(url, saved, false)
		mp := mediacore.MpCreate(bs.mediaSys, pm, "test", mediacore.MPVideo)
		done := make(chan played, 1)
		go func() {
			e, err := bs.BeFilePlayvideo(url, mp, nil, nil, &VideoArgs{
				Flags: BackendVideoNoAudio, CanonicalURL: url, ResumeMode: VideoResumeAsk})
			done <- played{e, err}
		}()
		return mp, done
	}
	returned := func(t *testing.T, done chan played) *mediacore.MediaEvent {
		t.Helper()
		select {
		case r := <-done:
			if r.err != nil {
				t.Fatal(r.err)
			}
			if pos, _ := mm.PlayInfoGetRestartPos(url, "", VideoResumeYes, nil); pos != saved {
				t.Fatalf("saved position = %d, want %d", pos, saved)
			}
			return toMediaEvent(r.e)
		case <-time.After(10 * time.Second):
			t.Fatal("player still waits")
			return nil
		}
	}

	// Stop alone does not end a play: the video page closes on it and sends
	// exit (/api/input/action/Stop, the key). The player loop gets all of it.
	t.Run("stop leaves the dialog to the exit that follows", func(t *testing.T) {
		mp, done := playFile(t)
		dialog(t, nil)
		sent := []*mediacore.MediaEvent{action(event.ACTION_STOP),
			action(event.ACTION_EJECT),
			{Type: int(event.EVENT_PLAYQUEUE_JUMP),
				Data: &event.Event{Type: event.EVENT_PLAYQUEUE_JUMP}}}
		for _, e := range sent {
			mediacore.MpEnqueueEvent(mp, e)
		}
		staysOpen(t)
		sent = append(sent, exit())
		mediacore.MpEnqueueEvent(mp, sent[3])
		if e := returned(t, done); e != nil {
			t.Fatalf("played and returned %v", e)
		}
		var got []*mediacore.MediaEvent
		for e := mediacore.MpDequeueEventDeadline(mp, 0); e != nil; e = mediacore.MpDequeueEventDeadline(mp, 0) {
			got = append(got, e)
		}
		if !slices.Equal(got, sent) {
			t.Fatalf("player loop gets %v, want %v", got, sent)
		}
	})

	t.Run("other events leave the dialog, the answer plays", func(t *testing.T) {
		mp, done := playFile(t)
		d := dialog(t, nil)
		for _, e := range []*mediacore.MediaEvent{
			action(event.ACTION_PAUSE), action(event.ACTION_SEEK_FORWARD),
			action(event.ACTION_VOLUME_UP),
			{Type: int(event.EVENT_SELECT_AUDIO_TRACK), Data: em.CreateSelectTrack(
				"audio:off", event.EVENT_SELECT_AUDIO_TRACK, true)},
		} {
			mediacore.MpEnqueueEvent(mp, e)
		}
		staysOpen(t)
		// read by the player itself, before it takes the queued seek
		from := make(chan float32, 1)
		bs.SetPlaybackInfoFn(func(op videopkg.VPIOp, _ *htsmsg.HTSMsg, _, _ *propcore.Prop) {
			if op == videopkg.VPIStart {
				from <- mp.PropCurrentTime.GetFloat()
			}
		})
		defer bs.SetPlaybackInfoFn(nil)
		ok := em.CreateAction(event.ACTION_OK)
		pm.SendExtEvent(d.GetChild("eventSink"), &ok.Event)
		select {
		case sec := <-from:
			if sec != saved/1000 {
				t.Fatalf("plays from %v s, want %d", sec, saved/1000)
			}
		case <-time.After(10 * time.Second):
			t.Fatal("no playback")
		}
		waitFor(t, "the dialog to go", func() bool { return len(popups()) == 0 })
		end := exit()
		mediacore.MpEnqueueEvent(mp, end)
		// A player that gave up on one of them returns nil instead.
		if e := returned(t, done); e != end {
			t.Fatalf("returned %v, want the exit that ended playback", e)
		}
	})

	t.Run("exit between the answer and the end of the watch", func(t *testing.T) {
		mm.PlayInfoSetRestartPos(url, saved, false)
		mp := mediacore.MpCreate(bs.mediaSys, pm, "test", mediacore.MPVideo)
		result := make(chan bool, 1)
		go func() {
			_, aborted := mm.PlayInfoGetRestartPos(url, "", VideoResumeAsk,
				func() (<-chan struct{}, func() bool) {
					end, ended := mp.WatchPlayEnd()
					return end, func() bool {
						mediacore.MpEnqueueEvent(mp, exit())
						return ended()
					}
				})
			result <- aborted
		}()
		ok := em.CreateAction(event.ACTION_OK)
		pm.SendExtEvent(dialog(t, nil).GetChild("eventSink"), &ok.Event)
		select {
		case aborted := <-result:
			if !aborted {
				t.Fatal("the play had ended, yet it was told to start")
			}
		case <-time.After(10 * time.Second):
			t.Fatal("no answer taken")
		}
	})
}
