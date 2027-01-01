package hls

import (
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	fileaccess "github.com/czz/movian-go/internal/fileaccess"
	mc "github.com/czz/movian-go/internal/media/core"
	ml "github.com/czz/movian-go/internal/media/libav"
	prop "github.com/czz/movian-go/internal/prop"
)

// tsTablePacket uses adaptation padding to leave exactly payload bytes.
func tsTablePacket(payload []byte, start bool) []byte {
	p := make([]byte, 188)
	p[0], p[3] = 0x47, 0x30
	if start {
		p[1] = 0x40
	}
	p[4] = byte(183 - len(payload))
	copy(p[188-len(payload):], payload)
	return p
}

func TestTSTableAfterStuffing(t *testing.T) {
	section := []byte{0, 0, 8, 1, 2, 3, 4, 5, 6, 7, 8}
	for _, split := range []bool{false, true} {
		name := "whole"
		if split {
			name = "split"
		}
		t.Run(name, func(t *testing.T) {
			var table tsTable
			var received [][]byte
			cb := func(_ any, data []byte) { received = append(received, append([]byte(nil), data...)) }
			first := append([]byte{0}, section...)
			first = append(first, 0xff, 0xff, 0xff, 0xff)
			parseTable(&table, tsTablePacket(first, true), cb, nil)
			if split {
				parseTable(&table, tsTablePacket(append([]byte{0}, section[:5]...), true), cb, nil)
				parseTable(&table, tsTablePacket(section[5:], false), cb, nil)
			} else {
				parseTable(&table, tsTablePacket(append([]byte{0}, section...), true), cb, nil)
			}
			want := []byte{1, 2, 3, 4}
			if len(received) != 2 || !bytes.Equal(received[0], want) || !bytes.Equal(received[1], want) {
				t.Fatalf("received sections %x, want two %x", received, want)
			}
		})
	}
}

func TestTSTablePointerAndMultipleSections(t *testing.T) {
	sectionA := []byte{0, 0, 8, 1, 2, 3, 4, 5, 6, 7, 8}
	sectionB := []byte{0, 0, 8, 9, 10, 11, 12, 5, 6, 7, 8}
	var table tsTable
	var received [][]byte
	cb := func(_ any, data []byte) { received = append(received, append([]byte(nil), data...)) }

	parseTable(&table, tsTablePacket(append([]byte{0}, sectionA[:5]...), true), cb, nil)
	payload := append([]byte{byte(len(sectionA) - 5)}, sectionA[5:]...)
	payload = append(payload, sectionB...)
	payload = append(payload, []byte{0, 0, 1, 0}...) // A section shorter than seven bytes is ignored.
	payload = append(payload, sectionA...)
	parseTable(&table, tsTablePacket(payload, true), cb, nil)

	if len(received) != 3 || !bytes.Equal(received[0], []byte{1, 2, 3, 4}) ||
		!bytes.Equal(received[1], []byte{9, 10, 11, 12}) ||
		!bytes.Equal(received[2], []byte{1, 2, 3, 4}) {
		t.Fatalf("sections across pointer and payload = %x", received)
	}
}

func TestTSDemuxContinuesAfterDiscontinuity(t *testing.T) {
	ml.RegisterLibavCodecs()
	files := http.FileServer(http.Dir("testdata/rendition/ts"))
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/a.m3u8" {
			fmt.Fprint(w, "#EXTM3U\n#EXT-X-TARGETDURATION:4\n#EXTINF:4,\na-000.ts\n#EXT-X-DISCONTINUITY\n#EXTINF:4,\na-000.ts\n#EXT-X-ENDLIST\n")
			return
		}
		files.ServeHTTP(w, r)
	}))
	defer server.Close()
	pm := prop.NewPropManager()
	ms := mc.MediaStart(pm)
	mp := mc.MpCreate(ms, pm, "ts-discontinuity", mc.MPPrimaable)
	defer mc.MpDestroy(mp)
	mp.FAM = fileaccess.NewFileAccessManager(pm, nil)
	mp.FAM.RegisterProtocols()
	mp.BufferLimit = 1 << 24
	h := &hls{MP: mp, BaseURL: server.URL + "/master.m3u8"}
	hlsDemuxerSetup(&h.Primary, h, "primary")
	hlsDemuxerSetup(&h.Audio, h, "audio")
	defer func() { hlsDemuxerClose(mp, &h.Audio); hlsDemuxerClose(mp, &h.Primary); hlsFreeAudioTracks(h) }()
	hlsExtXMedia(h, `TYPE=AUDIO,GROUP-ID="audio",NAME="A",URI="a.m3u8"`)
	mp.Audio.Stream = 1
	h.Audio.Current = hlsSelectDefaultVariant(&h.Audio)
	h.Audio.PendingStream = 1
	var first, last int64
	found := false
	for range 10000 {
		b := hlsDemuxerGetAudio(h)
		if b.mb == nil {
			if b.code == codeEOF {
				break
			}
			continue
		}
		mb := b.mb
		if mb.Sequence == 1 {
			last = mb.DTS
		} else if mb.Sequence == 2 && !found {
			first, found = mb.DTS, true
		}
		if e := enqueueBuffer(mp, mp.Audio, mb, h, h.Audio.Current); e != nil {
			t.Fatalf("unexpected event %v", e)
		}
		h.Audio.Mb = mbRef{}
	}
	if !found {
		t.Fatal("no audio packets after discontinuity")
	}
	if last == 0 || first < last || first-last > 100000 {
		t.Fatalf("timestamps across join: before=%d after=%d", last, first)
	}
}
