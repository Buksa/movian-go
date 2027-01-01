package libav

import (
	"bytes"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/czz/movian-go/internal/drm/cdm"
	"github.com/czz/movian-go/internal/drm/cenc"
	"github.com/czz/movian-go/internal/drm/pipe"
	"github.com/czz/movian-go/internal/libav"
	mediacore "github.com/czz/movian-go/internal/media/core"
	"github.com/czz/movian-go/internal/video/decoder"
)

// fakeSurface logs what a hardware decoder is asked to do. Only the decoder
// thread writes the log; the tests read it after done, or after Stop.
type fakeSurface struct {
	parameterSets
	cancels int // opens whose surface wait is given up
	name    string
	log     *[]string
	needs   int // opens that ask for more buffers first
	fail    error
	onSend  func(data string)
}

func (f *fakeSurface) note(s string) { *f.log = append(*f.log, s+" "+f.name) }

func (f *fakeSurface) open(*mediacore.MediaCodec, *mediacore.MediaBuf) (bool, error) {
	if f.cancels > 0 {
		f.cancels--
		return false, errSurfaceWaitCancelled
	}
	if f.needs > 0 {
		f.needs--
		return false, nil
	}
	f.note("open")
	return f.fail == nil, f.fail
}

func (f *fakeSurface) send(_ *mediacore.MediaCodec, _ *VideoDecoder, _ *mediacore.MediaQueue, mb *mediacore.MediaBuf) {
	f.note("send " + string(mb.Payload()))
	if f.onSend != nil {
		f.onSend(string(mb.Payload()))
	}
}

func (f *fakeSurface) drain(*mediacore.MediaCodec, *VideoDecoder, *mediacore.MediaQueue) {
	f.note("drain")
}
func (f *fakeSurface) reset(*mediacore.MediaCodec)   { f.note("reset") }
func (f *fakeSurface) release(*mediacore.MediaCodec) { f.note("release") }
func (f *fakeSurface) close(*mediacore.MediaCodec)   { f.note("close") }

func noSoftware(*mediacore.MediaCodec) error { return errors.New("unexpected software fallback") }

func lateTestCodec(f *fakeSurface, software func(*mediacore.MediaCodec) error) *mediacore.MediaCodec {
	mc := &mediacore.MediaCodec{RefCount: 1}
	newLateCodec(mc, f, software)
	return mc
}

// decodeAll queues the buffers, runs a video decoder until last has been
// decoded and stops it.
func decodeAll(t *testing.T, last <-chan struct{}, bufs []*mediacore.MediaBuf) {
	t.Helper()
	mp := mediacore.MpCreate(&mediacore.MediaSystem{}, nil, "test", 0)
	for _, mb := range bufs {
		mb.Codec = mediacore.MediaCodecRef(mb.Codec)
		mediacore.MbEnqueueAlways(mp, mp.Video, mb)
	}
	vd := decoder.NewVideoDecoder(mp)
	defer vd.Stop()
	select {
	case <-last:
	case <-time.After(5 * time.Second):
		t.Fatal("the last buffer was not decoded")
	}
}

func videoBuf(mc *mediacore.MediaCodec, data string) *mediacore.MediaBuf {
	return &mediacore.MediaBuf{DataType: int(mediacore.MBVideo), Codec: mc,
		Data: []byte(data), Size: len(data)}
}

// A demuxer opens codecs that the decoder may reach late or never. Opening one
// must leave the picture of the current codec alone, and every buffer queued
// for it must be decoded before the next codec takes the surface. A codec the
// demuxer keeps and comes back to opens again.
func TestLateCodecTakesSurfaceWhenReached(t *testing.T) {
	var log []string
	last := make(chan struct{})
	a := &fakeSurface{name: "a", log: &log, onSend: func(d string) {
		if d == "back" {
			close(last)
		}
	}}
	first := lateTestCodec(a, noSoftware)
	second := lateTestCodec(&fakeSurface{name: "b", log: &log}, noSoftware)
	lateTestCodec(&fakeSurface{name: "never", log: &log}, noSoftware)

	var bufs []*mediacore.MediaBuf
	want := []string{"open a"}
	for i := range 100 {
		bufs = append(bufs, videoBuf(first, fmt.Sprint(i)))
		want = append(want, fmt.Sprintf("send %d a", i))
	}
	bufs = append(bufs, videoBuf(second, "new"), videoBuf(first, "back"))
	want = append(want, "drain a", "release a", "open b", "send new b",
		"drain b", "release b", "open a", "send back a", "release a")

	decodeAll(t, last, bufs)

	if !slices.Equal(log, want) {
		t.Fatalf("got\n%s\nwant\n%s", strings.Join(log, "\n"), strings.Join(want, "\n"))
	}
}

// A codec that cannot open goes on in software, from the buffers it was given,
// and the flush flag of its first buffer does not lose it.
func TestLateCodecFailedOpenFallsBackToSoftware(t *testing.T) {
	var log []string
	last := make(chan struct{})
	software := func(mc *mediacore.MediaCodec) error {
		mc.Decode = func(_ *mediacore.MediaCodec, _ any, _ *mediacore.MediaQueue, mb *mediacore.MediaBuf, _ int) {
			log = append(log, "software "+string(mb.Payload()))
			if string(mb.Payload()) == "3" {
				close(last)
			}
		}
		return nil
	}
	// two buffers before the parameter sets are complete, then open fails
	mc := lateTestCodec(&fakeSurface{name: "a", log: &log, needs: 2,
		fail: errors.New("configure failed")}, software)
	flagged := videoBuf(mc, "0")
	flagged.Flags.Flush = true

	decodeAll(t, last, []*mediacore.MediaBuf{flagged, videoBuf(mc, "1"),
		videoBuf(mc, "2"), videoBuf(mc, "3")})

	want := []string{"open a", "close a", "software 0", "software 1", "software 2", "software 3"}
	if !slices.Equal(log, want) {
		t.Fatalf("got %q, want %q", log, want)
	}
}

// A surface wait that was given up is not a failed open: the codec stays a
// hardware codec, the next buffer asks again and nothing is lost when the
// surface is back.
func TestLateCodecCancelledWaitTriesAgain(t *testing.T) {
	var log []string
	last := make(chan struct{})
	mc := lateTestCodec(&fakeSurface{name: "a", log: &log, cancels: 2,
		onSend: func(d string) {
			if d == "2" {
				close(last)
			}
		}}, noSoftware)

	decodeAll(t, last, []*mediacore.MediaBuf{videoBuf(mc, "0"), videoBuf(mc, "1"),
		videoBuf(mc, "2")})

	want := []string{"open a", "send 0 a", "send 1 a", "send 2 a", "release a"}
	if !slices.Equal(log, want) {
		t.Fatalf("got %q, want %q", log, want)
	}
}

// A seek gives up the wait: what was held belongs to the old position.
func TestLateCodecSeekAfterCancelledWait(t *testing.T) {
	var log []string
	mc := lateTestCodec(&fakeSurface{name: "a", log: &log, cancels: 1}, noSoftware)
	vd := &decoder.VideoDecoder{}

	mc.Decode(mc, vd, nil, videoBuf(mc, "old"), 0)
	mc.Flush(mc, vd)
	mc.Decode(mc, vd, nil, videoBuf(mc, "new"), 0)

	if want := []string{"open a", "send new a"}; !slices.Equal(log, want) {
		t.Fatalf("got %q, want %q", log, want)
	}
}

// harvestingSurface opens once its stream has shown both parameter sets, as the
// MediaCodec decoder does.
type harvestingSurface struct {
	fakeSurface
	extradata []byte
}

func (f *harvestingSurface) open(mc *mediacore.MediaCodec, mb *mediacore.MediaBuf) (bool, error) {
	var ready bool
	f.extradata, ready = f.harvest(mc.CodecID, mb.Payload())
	return ready, nil
}

// A seek discards the buffers, so the parameter sets taken from them must go
// too: the PPS after it may be of another configuration.
func TestLateCodecSeekForgetsParameterSets(t *testing.T) {
	var log []string
	f := &harvestingSurface{fakeSurface: fakeSurface{name: "a", log: &log}}
	mc := &mediacore.MediaCodec{RefCount: 1, CodecID: codecIDH264}
	newLateCodec(mc, f, noSoftware)
	vd := &decoder.VideoDecoder{}
	unit := func(header, body byte) *mediacore.MediaBuf {
		// an access unit delimiter ends the set
		return videoBuf(mc, string([]byte{0, 0, 0, 1, header, body, 0, 0, 1, 0x09}))
	}

	mc.Decode(mc, vd, nil, unit(0x67, 'A'), 0) // SPS of configuration A
	mc.Flush(mc, vd)
	mc.Decode(mc, vd, nil, unit(0x68, 'B'), 0) // PPS of configuration B
	if len(log) != 0 {
		t.Fatalf("opened with the parameter sets of before the seek: %x", f.extradata)
	}
	mc.Decode(mc, vd, nil, unit(0x67, 'B'), 0)

	want := []byte{0, 0, 0, 1, 0x67, 'B', 0, 0, 0, 1, 0x68, 'B'}
	if !slices.Equal(f.extradata, want) {
		t.Fatalf("extradata %x, want %x", f.extradata, want)
	}
}

// xorSession is a key system whose cipher flips every byte, for one IV.
type xorSession struct{ iv []byte }

func (xorSession) LicenseRequest() *cdm.LicenseRequest { return nil }
func (xorSession) Update([]byte) error                 { return nil }
func (xorSession) Usable() bool                        { return true }
func (xorSession) Close()                              {}
func (s xorSession) DecryptSample(sample []byte, info *cenc.SampleInfo) error {
	if !bytes.Equal(info.IV, s.iv) {
		return errors.New("wrong IV")
	}
	for i := range sample {
		sample[i] ^= 0xff
	}
	return nil
}

// decryptingSurface reads a packet as the MediaCodec decoder does.
type decryptingSurface struct {
	fakeSurface
	sent []*libav.AVPacket
}

func (f *decryptingSurface) send(mc *mediacore.MediaCodec, _ *VideoDecoder, _ *mediacore.MediaQueue, mb *mediacore.MediaBuf) {
	if mb.Pkt != nil {
		if err := DRMDecryptPacket(mc, mb.Pkt); err != nil {
			f.note("decrypt: " + err.Error())
		}
		f.sent = append(f.sent, mb.Pkt)
	}
	f.note("send " + string(mb.Payload()))
}

// packetBuf is a buffer as the fMP4 demuxers make it.
func packetBuf(t *testing.T, mc *mediacore.MediaCodec, data []byte) *mediacore.MediaBuf {
	t.Helper()
	pkt := AvPacketFromInfo(&AVPacketInfo{Data: data})
	if pkt == nil {
		t.Fatal("no packet")
	}
	return &mediacore.MediaBuf{DataType: int(mediacore.MBVideo), Codec: mc, Pkt: pkt}
}

// An encrypted packet held for a late open keeps what is needed to decrypt it,
// after the caller has freed its own reference.
func TestLateCodecReplaysEncryptedPacket(t *testing.T) {
	var log []string
	f := &decryptingSurface{fakeSurface: fakeSurface{name: "a", log: &log, cancels: 1}}
	mc := &mediacore.MediaCodec{RefCount: 1}
	newLateCodec(mc, f, noSoftware)
	iv := []byte("01234567")
	d := pipe.New()
	d.AttachSession([16]byte{1}, xorSession{iv})
	mc.DRM = d
	vd := &decoder.VideoDecoder{}

	enc := []byte("secret")
	for i := range enc {
		enc[i] ^= 0xff
	}
	mb := packetBuf(t, mc, enc)
	if !SetPacketEncryptionInfo(mb.Pkt, &cenc.SampleInfo{Scheme: cenc.SchemeCenc,
		KeyID: make([]byte, 16), IV: iv}) {
		t.Fatal("no side data")
	}
	mc.Decode(mc, vd, nil, mb, 0) // the wait is given up
	libav.AvPacketFree(mb.Pkt)
	mc.Decode(mc, vd, nil, videoBuf(mc, "clear"), 0)

	want := []string{"open a", "send secret a", "send clear a"}
	if !slices.Equal(log, want) {
		t.Fatalf("got %q, want %q", log, want)
	}
	if len(f.sent) != 1 || f.sent[0].CPtr() != nil {
		t.Fatal("the held packet was not freed after the replay")
	}
}

// Whatever gives the held buffers up frees their packets.
func TestLateCodecDropsHeldPackets(t *testing.T) {
	vd := &decoder.VideoDecoder{}
	for name, drop := range map[string]func(*testing.T, *mediacore.MediaCodec){
		"flush":   func(_ *testing.T, mc *mediacore.MediaCodec) { mc.Flush(mc, vd) },
		"suspend": func(_ *testing.T, mc *mediacore.MediaCodec) { mc.Suspend(mc, vd, nil) },
		"close":   func(_ *testing.T, mc *mediacore.MediaCodec) { mc.Close(mc) },
		"overflow": func(t *testing.T, mc *mediacore.MediaCodec) {
			mc.Decode(mc, vd, nil, videoBuf(mc, string(make([]byte, lateHeldMax))), 0)
		},
	} {
		var log []string
		f := &fakeSurface{name: "a", log: &log, cancels: 2}
		l := &lateCodec{dec: f, software: noSoftware}
		mc := &mediacore.MediaCodec{RefCount: 1}
		mc.Decode, mc.Flush, mc.Suspend, mc.Close = l.decode, l.flush, l.suspend, l.close
		mb := packetBuf(t, mc, []byte("x"))
		mc.Decode(mc, vd, nil, mb, 0)
		libav.AvPacketFree(mb.Pkt)
		held := l.held[0].Pkt

		drop(t, mc)

		if held.CPtr() != nil {
			t.Errorf("%s: the held packet was not freed", name)
		}
	}
}

// Past the limit nothing between keyframes is decoded: what was held goes and
// decoding starts again at the next keyframe.
func TestLateCodecOverflowWaitsForKeyframe(t *testing.T) {
	var log []string
	mc := lateTestCodec(&fakeSurface{name: "a", log: &log, cancels: 2}, noSoftware)
	vd := &decoder.VideoDecoder{}
	decode := func(data string, key bool) {
		mb := videoBuf(mc, data)
		mb.Flags.Keyframe = key
		mc.Decode(mc, vd, nil, mb, 0)
	}

	decode(string(make([]byte, lateHeldMax)), true)
	decode("a", false) // one byte too many
	decode("b", false)
	if len(log) != 0 {
		t.Fatalf("decoded without a keyframe: %d calls", len(log))
	}
	decode("K", true)
	decode("c", false)

	if want := []string{"open a", "send K a", "send c a"}; !slices.Equal(log, want) {
		t.Fatalf("got %d calls, want %q", len(log), want)
	}
}

// The wait for a keyframe ends: on a flush, on a suspend, and after
// lateHeldMax bytes from a source that marks no later one.
func TestLateCodecKeyframeWaitEnds(t *testing.T) {
	vd := &decoder.VideoDecoder{}
	big := string(make([]byte, lateHeldMax))
	for name, end := range map[string]func(*mediacore.MediaCodec){
		"flush":   func(mc *mediacore.MediaCodec) { mc.Flush(mc, vd) },
		"suspend": func(mc *mediacore.MediaCodec) { mc.Suspend(mc, vd, nil) },
		"limit":   func(mc *mediacore.MediaCodec) { mc.Decode(mc, vd, nil, videoBuf(mc, big), 0) },
	} {
		var log []string
		mc := lateTestCodec(&fakeSurface{name: "a", log: &log, cancels: 2}, noSoftware)
		key := videoBuf(mc, big)
		key.Flags.Keyframe = true
		mc.Decode(mc, vd, nil, key, 0)
		mc.Decode(mc, vd, nil, videoBuf(mc, "x"), 0) // one byte too many
		mc.Decode(mc, vd, nil, videoBuf(mc, "y"), 0)

		end(mc)
		mc.Decode(mc, vd, nil, videoBuf(mc, "b"), 0)

		if !slices.Contains(log, "send b a") || slices.Contains(log, "send y a") {
			t.Errorf("%s: %d calls, want b decoded and y not", name, len(log))
		}
	}
}

// A packet over the limit is not kept. A source that marks keyframes starts
// again at the next one.
func TestLateCodecDoesNotKeepOversizedPacket(t *testing.T) {
	vd := &decoder.VideoDecoder{}
	for marked, want := range map[bool][]string{
		false: {"open a", "send a a", "send K a"},
		true:  {"open a", "send K a"},
	} {
		var log []string
		mc := lateTestCodec(&fakeSurface{name: "a", log: &log, cancels: 1}, noSoftware)
		decode := func(data string, key bool) {
			mb := videoBuf(mc, data)
			mb.Flags.Keyframe = key
			mc.Decode(mc, vd, nil, mb, 0)
		}

		decode(string(make([]byte, lateHeldMax+1)), marked)
		decode("a", false)
		decode("K", true)

		if !slices.Equal(log, want) {
			t.Errorf("marked=%v: %d calls, want %q", marked, len(log), want)
		}
	}
}

// A stream that shows no parameter sets within the limit goes to software, with
// every buffer once and in order.
func TestLateCodecNoParameterSetsWithinLimit(t *testing.T) {
	var log []string
	var got []int
	var replayed *byte // data of the last buffer software got
	software := func(mc *mediacore.MediaCodec) error {
		mc.Decode = func(_ *mediacore.MediaCodec, _ any, _ *mediacore.MediaQueue, mb *mediacore.MediaBuf, _ int) {
			got = append(got, len(mb.Payload()))
			replayed = &mb.Payload()[0]
		}
		return nil
	}
	mc := lateTestCodec(&fakeSurface{name: "a", log: &log, needs: 9}, software)
	vd := &decoder.VideoDecoder{}

	mc.Decode(mc, vd, nil, videoBuf(mc, "0"), 0)
	last := videoBuf(mc, string(make([]byte, lateHeldMax)))
	mc.Decode(mc, vd, nil, last, 0)

	if want := []int{1, lateHeldMax}; !slices.Equal(got, want) {
		t.Fatalf("software got buffers of %v bytes, want %v", got, want)
	}
	if replayed != &last.Data[0] {
		t.Fatal("the buffer over the limit was copied")
	}
}

// A set that ends its buffer is harvested whole.
func TestHarvestParameterSetAtEndOfBuffer(t *testing.T) {
	ps := map[int][]byte{}
	ffmcHarvestNALs(codecIDH264, []byte{0, 0, 1, 0x67, 0x11, 0x22, 0x33}, ps)
	if want := []byte{0x67, 0x11, 0x22, 0x33}; !slices.Equal(ps[7], want) {
		t.Fatalf("harvested %x, want %x", ps[7], want)
	}
}
