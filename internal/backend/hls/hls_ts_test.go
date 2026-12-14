package hls

import (
	"testing"

	mediacore "github.com/czz/movian-go/internal/media/core"
)

// A video packet with a PTS must drive the clock, and the flag must
// survive into the decoder's meta, or currenttime and restartposition
// are never set.
func TestEnqueuePacketDrivesClock(t *testing.T) {
	hd := &hlsDemuxer{LastDTS: mediacore.PTSUnset}
	td := &tsDemuxer{MP: &mediacore.MediaPipe{}, HD: hd}
	hs := &hlsSegment{
		TSOffset:             mediacore.PTSUnset,
		DiscontinuitySegment: &hlsDiscontinuitySegment{Offset: mediacore.PTSUnset},
	}
	var logged bool
	enqueuePacketCommon(td, nil, []byte{0}, 1000, 1000, 1, hs, 0, nil,
		int(mediacore.MBVideo), 0, false, 0, 0, &logged, hd)

	if len(td.Packets) != 1 {
		t.Fatalf("packets = %d, want 1", len(td.Packets))
	}
	mb := td.Packets[0]
	if mb.DriveClock != 1 {
		t.Fatalf("mb.DriveClock = %d, want 1", mb.DriveClock)
	}
	var mbm mediacore.MediaBufMeta
	mediacore.CopyMbmFromMb(&mbm, mb)
	if mbm.DriveClock != 1 {
		t.Fatalf("mbm.DriveClock = %d, want 1", mbm.DriveClock)
	}
}
