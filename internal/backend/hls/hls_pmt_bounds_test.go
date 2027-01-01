package hls

import (
	"fmt"
	"slices"
	"testing"

	"github.com/czz/movian-go/internal/libav"
	mc "github.com/czz/movian-go/internal/media/core"
	ml "github.com/czz/movian-go/internal/media/libav"
	prop "github.com/czz/movian-go/internal/prop"
)

func TestPMTTruncatedDescriptors(t *testing.T) {
	// One program descriptor and one data stream with a descriptor.
	valid := []byte{
		0, 0, 0, 0, 0, 0, 0, 0xf0, 3,
		0x80, 1, 0x22,
		0x15, 0xe1, 1, 0xf0, 3,
		0x80, 1, 0x33,
	}
	for n := 0; n <= len(valid); n++ {
		t.Run(fmt.Sprintf("prefix-%d", n), func(t *testing.T) {
			h := &hls{}
			h.Primary.HLS = h
			td := &tsDemuxer{HD: &h.Primary}
			handlePMT(&tsService{Demuxer: td}, valid[:n])
			want := 0
			if n >= 17 {
				want = 1
			}
			if len(td.ElementaryStreams) != want {
				t.Fatalf("streams for %d bytes = %d, want %d", n, len(td.ElementaryStreams), want)
			}
		})
	}
}

func TestPMTSloppyDescriptorCompatibility(t *testing.T) {
	header := []byte{0, 0, 0, 0, 0, 0, 0, 0xf0, 0}
	stream1 := []byte{0x15, 0xe1, 1, 0xf0, 0}
	stream2 := []byte{0x15, 0xe1, 2, 0xf0, 0}
	tests := []struct {
		name string
		data []byte
		want []uint16
	}{
		{"program descriptor crosses loop", []byte{0, 0, 0, 0, 0, 0, 0, 0xf0, 2, 0x80, 1, 0x22, 0x15, 0xe1, 1, 0xf0, 0}, []uint16{257}},
		{"stream descriptor crosses loop", append(append(slices.Clone(header), []byte{0x15, 0xe1, 1, 0xf0, 2, 0x80, 1, 0x22}...), stream2...), []uint16{257, 258}},
		{"stray byte in last stream loop", append(append(slices.Clone(header), stream1...), []byte{0x15, 0xe1, 2, 0xf0, 1, 0xaa}...), []uint16{257, 258}},
		{"last stream loop exceeds section", append(append(slices.Clone(header), stream1...), []byte{0x15, 0xe1, 2, 0xf0, 4, 0x80, 0}...), []uint16{257, 258}},
		{"descriptor exceeds section", append(slices.Clone(header), []byte{0x15, 0xe1, 1, 0xf0, 2, 0x80, 0xff, 0xaa, 0xbb, 0xcc, 0xdd}...), []uint16{257}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			h := &hls{}
			h.Primary.HLS = h
			td := &tsDemuxer{HD: &h.Primary}
			handlePMT(&tsService{Demuxer: td}, tc.data)
			var got []uint16
			for _, es := range td.ElementaryStreams {
				got = append(got, es.Pid)
			}
			slices.Sort(got)
			if !slices.Equal(got, tc.want) {
				t.Fatalf("streams = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestPMTLengthBytesAtEveryTruncation(t *testing.T) {
	valid := []byte{0, 0, 0, 0, 0, 0, 0, 0xf0, 3, 0x80, 1, 0x22, 0x15, 0xe1, 1, 0xf0, 3, 0x80, 1, 0x33}
	ml.RegisterLibavCodecs()
	pm := prop.NewPropManager()
	ms := mc.MediaStart(pm)
	mp := mc.MpCreate(ms, pm, "pmt-lengths", mc.MPPrimaable)
	defer mc.MpDestroy(mp)
	h := &hls{MP: mp}
	h.Primary.HLS = h
	h.CodecH264 = mc.MediaCodecCreate(mc.CodecID(libav.AVCodecIDH264), 1, nil, nil, nil, mp)
	defer mc.MediaCodecDeref(h.CodecH264)
	for _, pos := range []int{7, 8, 10, 15, 16, 18} {
		for value := range 256 {
			data := slices.Clone(valid)
			data[pos] = byte(value)
			for n := 0; n <= len(data); n++ {
				td := &tsDemuxer{MP: mp, HD: &h.Primary}
				handlePMT(&tsService{Demuxer: td}, data[:n])
				td.destroy()
				hlsFreeAudioTracks(h)
			}
		}
	}
}

func TestPATTruncatedEntries(t *testing.T) {
	pat := []byte{0, 0, 0, 0, 0, 0, 1, 0xe1, 0}
	for n := 0; n <= len(pat); n++ {
		t.Run(fmt.Sprintf("prefix-%d", n), func(t *testing.T) {
			td := &tsDemuxer{}
			handlePAT(td, pat[:n])
			want := 0
			if n == len(pat) {
				want = 1
			}
			if len(td.Services) != want || (want == 1 && td.Services[0].PMTPid != 256) {
				t.Fatalf("services for %d bytes = %v, want %d", n, td.Services, want)
			}
		})
	}
}
