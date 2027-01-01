package hls

import (
	"encoding/binary"
	"testing"

	"github.com/czz/movian-go/internal/libav"
	mediacore "github.com/czz/movian-go/internal/media/core"
)

func testADTSFrame(index byte) []byte {
	const size = 16
	b := make([]byte, size)
	b[0], b[1] = 0xff, 0xf1
	b[2] = 0x40 | index<<2
	b[3] = 0x80 | byte(size>>11)
	b[4] = byte(size >> 3)
	b[5] = byte(size&7)<<5 | 0x1f
	b[6] = 0xfc
	return b
}

func TestADTSTimestampsDoNotDrift(t *testing.T) {
	for _, tc := range []struct {
		name   string
		index  byte
		frames int
		want   int64
	}{
		{"22050", 7, 1292, 5400033},
		{"44100", 4, 2584, 5400033},
		{"48000", 3, 2813, 5400960},
	} {
		t.Run(tc.name, func(t *testing.T) {
			te := &tsES{BTS: mediacore.PTSUnset}
			frame := testADTSFrame(tc.index)
			pts, dts := te.adtsTimestamps(frame, 900000, 900000)
			if pts != 900000 || dts != 900000 {
				t.Fatalf("first PTS/DTS = %d/%d", pts, dts)
			}
			for range tc.frames - 1 {
				te.adtsTimestamps(frame, mediacore.PTSUnset, mediacore.PTSUnset)
			}
			pts, dts = te.adtsTimestamps(frame, mediacore.PTSUnset, mediacore.PTSUnset)
			if pts != 900000+tc.want || dts != pts {
				t.Fatalf("after %d frames: PTS/DTS=%d/%d, want %d", tc.frames, pts, dts, 900000+tc.want)
			}
			pts, _ = te.adtsTimestamps(frame, 8000000, 8000000)
			if pts != 8000000 {
				t.Fatalf("new timestamp = %d", pts)
			}
		})
	}
}

func TestADTSInvalidAndFormatChange(t *testing.T) {
	te := &tsES{BTS: mediacore.PTSUnset}
	te.adtsTimestamps(testADTSFrame(7), 900000, 900000)
	pts, dts := te.adtsTimestamps(testADTSFrame(4), mediacore.PTSUnset, mediacore.PTSUnset)
	if pts != mediacore.PTSUnset || dts != mediacore.PTSUnset {
		t.Fatalf("format change inherited timestamp %d/%d", pts, dts)
	}
	pts, _ = te.adtsTimestamps(testADTSFrame(4), 1000000, 1000000)
	if pts != 1000000 {
		t.Fatalf("new format timestamp = %d", pts)
	}
	pts, _ = te.adtsTimestamps([]byte{0xff}, mediacore.PTSUnset, mediacore.PTSUnset)
	if pts != mediacore.PTSUnset {
		t.Fatalf("junk chunk got timestamp %d", pts)
	}
	pts, _ = te.adtsTimestamps(testADTSFrame(4), mediacore.PTSUnset, mediacore.PTSUnset)
	if pts != 1002090 { // one 44.1 kHz frame after 1000000
		t.Fatalf("after junk: timestamp = %d", pts)
	}
}

func TestRawADTSCutFrameKeepsNextSegmentTimed(t *testing.T) {
	ctx := libav.AvcodecAllocContext3(nil)
	parser := libav.NewAvParser(int(libav.AVCodecIDAAC))
	if ctx == nil || parser == nil {
		t.Fatal("AAC parser unavailable")
	}
	defer libav.AvcodecFreeContext(ctx)
	mc := &mediacore.MediaCodec{CodecID: mediacore.CodecID(libav.AVCodecIDAAC), FmtCtx: ctx, ParserCtx: parser, RefCount: 1}
	defer func() { mc.ParserCtx.Close() }()
	mp := &mediacore.MediaPipe{MbPool: &mediacore.MediaBufPool{}, Audio: &mediacore.MediaQueue{}, Video: &mediacore.MediaQueue{}}
	h := &hls{MP: mp}
	h.Audio.HLS = h
	hv := &hlsVariant{Demuxer: &h.Audio, AudioStream: 1}
	td := &tsDemuxer{MP: mp, HD: &h.Audio}
	te := td.findES(0, 1)
	te.Codec, te.Stream = mc, 1

	const frames = 5
	probe := func(seq, cut int, start uint64) {
		data := append([]byte("ID3com.apple.streaming.transportStreamTimestamp\x00"), make([]byte, 8)...)
		binary.BigEndian.PutUint64(data[len(data)-8:], start)
		for range frames {
			data = append(data, testADTSFrame(7)...)
		}
		hs := &hlsSegment{Seq: seq, Variant: hv, TSOffset: mediacore.PTSUnset, DiscontinuitySegment: &hlsDiscontinuitySegment{Offset: 0}}
		hv.Segments = append(hv.Segments, hs)
		if probeNonMuxed(td, data[:len(data)-cut], hs) != 0 {
			t.Fatalf("segment %d probe failed", seq)
		}
	}
	probe(1, 1, 900000)
	td.Packets = nil
	probe(2, 0, 990000)
	if len(td.Packets) != frames {
		t.Fatalf("next segment packets = %d, want %d", len(td.Packets), frames)
	}
	for i, mb := range td.Packets {
		if mb.PTS == mediacore.PTSUnset {
			t.Fatalf("next segment packet %d has no timestamp", i)
		}
	}
}

func TestADTSFlushDiscardsOldTimestamp(t *testing.T) {
	ctx := libav.AvcodecAllocContext3(nil)
	parser := libav.NewAvParser(int(libav.AVCodecIDAAC))
	if ctx == nil || parser == nil {
		t.Fatal("AAC parser unavailable")
	}
	defer libav.AvcodecFreeContext(ctx)
	mc := &mediacore.MediaCodec{CodecID: mediacore.CodecID(libav.AVCodecIDAAC), FmtCtx: ctx, ParserCtx: parser}
	_, _, format := adtsFrameSamples(testADTSFrame(7))
	te := &tsES{Codec: mc, RawADTS: true, BTS: 900000, SampleRate: 22050, Samples: 1024, ADTSFormat: format}
	td := &tsDemuxer{ElementaryStreams: []*tsES{te}}
	hv := &hlsVariant{DemuxerPrivate: td}
	hlsTsDemuxerFlush(hv)
	defer mc.ParserCtx.Close()
	pts, dts := te.adtsTimestamps(testADTSFrame(7), mediacore.PTSUnset, mediacore.PTSUnset)
	if pts != mediacore.PTSUnset || dts != mediacore.PTSUnset {
		t.Fatalf("flush extended old timestamp: %d/%d", pts, dts)
	}
}

func TestRawADTSSwitchMergesAtPlaybackPosition(t *testing.T) {
	mp := &mediacore.MediaPipe{MbPool: &mediacore.MediaBufPool{}, BufferLimit: 1 << 30, StatsUpdateLimiter: 100000, Audio: &mediacore.MediaQueue{SeekTarget: mediacore.PTSUnset, LastDeqDTS: 34300000}, Video: &mediacore.MediaQueue{}}
	h := &hls{MP: mp}
	h.Audio.HLS = h
	h.Audio.CurrentStream = 1
	hv := &hlsVariant{Demuxer: &h.Audio, AudioStream: 1}
	hs := &hlsSegment{Seq: 2, Variant: hv, TSOffset: mediacore.PTSUnset, DiscontinuitySegment: &hlsDiscontinuitySegment{Offset: 0}}
	hv.Segments = []*hlsSegment{hs}
	ctx := libav.AvcodecAllocContext3(nil)
	parser := libav.NewAvParser(int(libav.AVCodecIDAAC))
	if ctx == nil || parser == nil {
		t.Fatal("AAC parser unavailable")
	}
	defer libav.AvcodecFreeContext(ctx)
	defer parser.Close()
	mc := &mediacore.MediaCodec{CodecID: mediacore.CodecID(libav.AVCodecIDAAC), FmtCtx: ctx, ParserCtx: parser, RefCount: 1}
	td := &tsDemuxer{MP: mp, HD: &h.Audio}
	te := td.findES(0, 1)
	te.Codec, te.Stream = mc, 1
	data := append([]byte("ID3com.apple.streaming.transportStreamTimestamp\x00"), make([]byte, 8)...)
	binary.BigEndian.PutUint64(data[len(data)-8:], 2697224)
	for range 215 {
		data = append(data, testADTSFrame(7)...)
	}
	mp.Audio.DemuxerFlags = HLSQueueMerge
	if probeNonMuxed(td, data, hs) != 0 {
		t.Fatal("raw probe failed")
	}
	for _, mb := range td.Packets {
		enqueueBuffer(mp, mp.Audio, mb, h, hv)
	}
	if len(mp.Audio.DataQueue) == 0 {
		t.Fatal("audio switch retained no packet")
	}
	first := mp.Audio.DataQueue[0]
	if first.Sequence != 2 || first.DTS != 34334511 {
		t.Fatalf("first accepted seq=%d dts=%d, want seq=2 dts=34334511", first.Sequence, first.DTS)
	}

	last := mp.Audio.DataQueue[len(mp.Audio.DataQueue)-1].PTS
	td.Packets = nil
	next := &hlsSegment{Seq: 3, Variant: hv, TSOffset: mediacore.PTSUnset, DiscontinuitySegment: hs.DiscontinuitySegment}
	hv.Segments = append(hv.Segments, next)
	binary.BigEndian.PutUint64(data[len("ID3com.apple.streaming.transportStreamTimestamp\x00"):], 3595837)
	if probeNonMuxed(td, data, next) != 0 {
		t.Fatal("next raw segment probe failed")
	}
	firstNext := mediacore.PTSUnset
	for _, mb := range td.Packets {
		if mb.Sequence == 2 {
			last = mb.PTS
		} else if mb.Sequence == 3 {
			firstNext = mb.PTS
			break
		}
	}
	if firstNext != 39953744 || firstNext-last < 46420 || firstNext-last > 46460 {
		t.Fatalf("segment boundary last=%d first=%d", last, firstNext)
	}
}

func TestUnknownAudioTimestampDoesNotStallMerge(t *testing.T) {
	mp := &mediacore.MediaPipe{MbPool: &mediacore.MediaBufPool{}, BufferLimit: 1 << 30, StatsUpdateLimiter: 100000, Audio: &mediacore.MediaQueue{SeekTarget: mediacore.PTSUnset, LastDeqDTS: 34300000}, Video: &mediacore.MediaQueue{}}
	h := &hls{MP: mp}
	h.Audio.CurrentStream = 1
	mp.Audio.DemuxerFlags = HLSQueueMerge
	mb := mediacore.MediaBufAllocUnlocked(mp, 1)
	mb.DataType = int(mediacore.MBAudio)
	mb.DTS = mediacore.PTSUnset
	mb.Stream = 1
	enqueueBuffer(mp, mp.Audio, mb, h, &hlsVariant{})
	if len(mp.Audio.DataQueue) != 1 || mp.Audio.DemuxerFlags&HLSQueueMerge != 0 {
		t.Fatal("unknown DTS stalled the audio merge")
	}
}
