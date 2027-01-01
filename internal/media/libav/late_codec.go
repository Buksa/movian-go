package libav

// A surface decoder (Android MediaCodec) takes the video surface when the
// video decoder reaches the first buffer of its codec, and gives it up when
// the decoder moves on. A demuxer opens codecs far ahead: one that took the
// surface then would take it from the picture still being shown. This part
// has no build tag so that the host tests can drive it.

import (
	"errors"

	"github.com/czz/movian-go/internal/libav"
	mediacore "github.com/czz/movian-go/internal/media/core"
)

// errSurfaceWaitCancelled is returned by open when the wait for the surface
// ended without one.
var errSurfaceWaitCancelled = errors.New("surface wait cancelled")

// lateHeldMax bounds the buffers held while a decoder waits to be opened.
const lateHeldMax = 16 << 20

// surfaceDecoder is the hardware half of a lateCodec.
type surfaceDecoder interface {
	// open takes the surface and opens the decoder for mb. It reports
	// false, without an error, when it needs more buffers first, and
	// errSurfaceWaitCancelled when it should be asked again.
	open(mc *mediacore.MediaCodec, mb *mediacore.MediaBuf) (bool, error)
	// forget drops what open collected from buffers that a flush discards.
	forget()
	send(mc *mediacore.MediaCodec, vd *VideoDecoder, mq *mediacore.MediaQueue, mb *mediacore.MediaBuf)
	// drain delivers the frames still inside the decoder.
	drain(mc *mediacore.MediaCodec, vd *VideoDecoder, mq *mediacore.MediaQueue)
	reset(mc *mediacore.MediaCodec)
	// release closes the decoder and gives up the surface; open may follow.
	release(mc *mediacore.MediaCodec)
	// close releases and frees everything.
	close(mc *mediacore.MediaCodec)
}

type lateCodec struct {
	dec surfaceDecoder
	// software turns mc into a software codec.
	software func(mc *mediacore.MediaCodec) error
	opened   bool
	held     []*mediacore.MediaBuf
	heldSize int
	// keyed: the source marks its keyframes. skip: held buffers were given
	// up, so buffers are dropped up to the next keyframe, or up to this many
	// bytes where none comes.
	keyed bool
	skip  int
}

// newLateCodec installs the callbacks on mc. Nothing touches the surface here.
func newLateCodec(mc *mediacore.MediaCodec, dec surfaceDecoder,
	software func(mc *mediacore.MediaCodec) error) {
	l := &lateCodec{dec: dec, software: software}
	mc.Decode = l.decode
	mc.Flush = l.flush
	mc.Suspend = l.suspend
	mc.Close = l.close
}

func (l *lateCodec) decode(mc *mediacore.MediaCodec, vdi any,
	mq *mediacore.MediaQueue, mb *mediacore.MediaBuf, reqsize int) {
	vd, _ := vdi.(*VideoDecoder)
	if vd == nil {
		return
	}
	if l.opened {
		switch {
		case mb == nil: // C: end of stream
			l.dec.drain(mc, vd, mq)
		case mb.Flags.Flush: // C: drain before the next segment, then reuse
			l.dec.drain(mc, vd, mq)
			l.dec.reset(mc)
		default:
			l.dec.send(mc, vd, mq, mb)
		}
		return
	}
	if mb == nil || len(mb.Payload()) == 0 {
		return
	}
	if mb.Flags.Keyframe {
		l.keyed, l.skip = true, 0
	}
	if l.skip > 0 {
		l.skip -= len(mb.Payload())
		return
	}

	// A flush flag means nothing to a decoder that is not open yet: the
	// buffer that carries it is decoded like any other.
	ready, err := l.dec.open(mc, mb)
	if errors.Is(err, errSurfaceWaitCancelled) {
		// Nothing failed: keep the buffer, the next one tries again. A
		// flush or a codec change that ended the wait drops what is held.
		if l.heldSize+len(mb.Payload()) > lateHeldMax {
			// Too much to keep: start again at a keyframe that fits,
			// this one or a later one.
			l.drop()
			if len(mb.Payload()) > lateHeldMax || l.keyed && !mb.Flags.Keyframe {
				if l.keyed {
					l.skip = lateHeldMax
				}
				return
			}
		}
		l.hold(mb)
		return
	}
	if err == nil && !ready {
		if l.heldSize+len(mb.Payload()) <= lateHeldMax {
			l.hold(mb)
			return
		}
		err = errors.New("no parameter sets in the stream")
	}
	held := l.held
	l.held, l.heldSize = nil, 0
	defer freeHeld(held) // after the replay; mb stays the caller's
	buffers := append(held, mb)

	if err == nil {
		l.opened = true
		for _, b := range buffers {
			l.dec.send(mc, vd, mq, b)
		}
		return
	}

	// No dead video: this codec goes on in software, from these buffers.
	lavTS.Error("MediaCodec", "%v, software decoding follows", err)
	l.dec.close(mc)
	mc.Decode, mc.Flush, mc.Suspend, mc.Close = nil, nil, nil, nil
	if err := l.software(mc); err != nil {
		lavTS.Error("MediaCodec", "software decoder: %v", err)
		return
	}
	for _, b := range buffers {
		mc.Decode(mc, vd, mq, b, reqsize)
	}
}

// hold keeps mb for the decoder that is not open yet. A packet is kept by
// reference, with its side data, which says how to decrypt it.
func (l *lateCodec) hold(mb *mediacore.MediaBuf) {
	c := *mb
	if mb.Pkt == nil {
		c.Data = append([]byte(nil), mb.Payload()...)
		c.Size = len(c.Data)
	} else if c.Pkt = libav.AvPacketAlloc(); c.Pkt == nil ||
		libav.AvPacketRefPtr(c.Pkt.CPtr(), mb.Pkt.CPtr()) != 0 {
		libav.AvPacketFree(c.Pkt)
		return // out of memory: this one is lost
	}
	l.held = append(l.held, &c)
	l.heldSize += len(mb.Payload())
}

// drop frees the held buffers and ends a wait for a keyframe.
func (l *lateCodec) drop() {
	freeHeld(l.held)
	l.held, l.heldSize, l.skip = nil, 0, 0
}

func freeHeld(held []*mediacore.MediaBuf) {
	for _, b := range held {
		libav.AvPacketFree(b.Pkt)
	}
}

func (l *lateCodec) flush(mc *mediacore.MediaCodec, _ any) {
	l.drop()
	if l.opened {
		l.dec.reset(mc)
	} else {
		l.dec.forget()
	}
}

func (l *lateCodec) suspend(mc *mediacore.MediaCodec, vdi any, mq *mediacore.MediaQueue) {
	if vd, _ := vdi.(*VideoDecoder); vd != nil && l.opened {
		l.dec.drain(mc, vd, mq)
	}
	l.opened = false
	l.drop()
	l.dec.release(mc)
}

func (l *lateCodec) close(mc *mediacore.MediaCodec) {
	l.drop()
	l.dec.close(mc)
}
