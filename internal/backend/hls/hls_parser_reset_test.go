package hls

import (
	"testing"

	"github.com/czz/movian-go/internal/libav"
	mediacore "github.com/czz/movian-go/internal/media/core"
)

// The H.264 parser is shared by all variants. A frame it still holds when a
// variant closes must not set the time base of the next variant's segment.
func TestClosedVariantLeavesNoFrameInSharedParser(t *testing.T) {
	ctx := libav.AvcodecAllocContext3(nil)
	parser := libav.NewAvParser(int(libav.AVCodecIDH264))
	if ctx == nil || parser == nil {
		t.Fatal("H.264 parser unavailable")
	}
	defer libav.AvcodecFreeContext(ctx)
	mc := &mediacore.MediaCodec{CodecID: mediacore.CodecID(libav.AVCodecIDH264), FmtCtx: ctx, ParserCtx: parser, RefCount: 100}
	defer func() { mc.ParserCtx.Close() }()
	mp := &mediacore.MediaPipe{MbPool: &mediacore.MediaBufPool{}, Audio: &mediacore.MediaQueue{}, Video: &mediacore.MediaQueue{}}
	h := &hls{MP: mp}
	h.Primary.HLS = h

	// An access unit delimiter and one IDR slice; the next delimiter ends it.
	accessUnit := []byte{0, 0, 0, 1, 0x09, 0xf0, 0, 0, 1, 0x65, 0x88, 0x84, 0x00, 0x33, 0xff}

	open := func() (*tsDemuxer, *tsES, *hlsVariant, *hlsSegment) {
		hv := &hlsVariant{Demuxer: &h.Primary}
		hs := &hlsSegment{Seq: 1, Variant: hv, TSOffset: mediacore.PTSUnset, DiscontinuitySegment: &hlsDiscontinuitySegment{Offset: 0}}
		hv.Segments = []*hlsSegment{hs}
		td := &tsDemuxer{MP: mp, HD: &h.Primary}
		te := td.findES(0, 1)
		te.Codec, te.DataType, te.CurrentSeq = mediacore.MediaCodecRef(mc), int(mediacore.MBVideo), 1
		hv.DemuxerPrivate = td
		return td, te, hv, hs
	}
	feed := func(td *tsDemuxer, te *tsES, hv *hlsVariant, ts int64) {
		te.PTS, te.DTS = ts, ts
		parseData(td, hv, te, accessUnit, len(accessUnit))
	}

	td, te, hv, _ := open()
	feed(td, te, hv, 2700000) // held by the parser
	hlsTsDemuxerClose(hv)

	td, te, hv, hs := open()
	feed(td, te, hv, 900000)
	feed(td, te, hv, 903000) // ends the first access unit
	if len(td.Packets) == 0 {
		t.Fatal("no frame out of the parser")
	}
	if want := rescale(900000); hs.TSOffset != want {
		t.Fatalf("segment time base = %d, want %d (first frame of the new variant)", hs.TSOffset, want)
	}
}
