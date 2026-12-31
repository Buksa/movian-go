package core

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	fileaccesscore "github.com/czz/movian-go/internal/fileaccess"
	mediacore "github.com/czz/movian-go/internal/media/core"
	propcore "github.com/czz/movian-go/internal/prop"
)

type probeReadProtocol struct {
	fam    *fileaccesscore.FileAccessManager
	reader *probeReadHandle
}

func (*probeReadProtocol) Name() string { return "probe-read" }
func (*probeReadProtocol) CanHandle(url string) bool {
	return strings.HasPrefix(url, "probe-read://")
}
func (*probeReadProtocol) Stat(string) (*fileaccesscore.FileStat, error) {
	return nil, nil
}
func (*probeReadProtocol) ScanDir(context.Context, string) (*fileaccesscore.Dir, error) {
	return nil, nil
}
func (p *probeReadProtocol) Open(url string, _ *fileaccesscore.OpenExtra) (*fileaccesscore.Handle, error) {
	return fileaccesscore.NewHandle(p.fam, p, url, p.reader, nil, p.reader,
		func() int64 { return -1 }), nil
}

type probeReadHandle struct {
	read        func([]byte) (int, error)
	calls       int
	seekCalls   int
	invalidSeek bool
}

func (r *probeReadHandle) Read(p []byte) (int, error) {
	r.calls++
	return r.read(p)
}
func (*probeReadHandle) Close() error { return nil }
func (r *probeReadHandle) Seek(offset int64, whence int) (int64, error) {
	r.seekCalls++
	r.invalidSeek = r.invalidSeek || offset != 0 || whence != io.SeekStart
	return 0, nil
}

func registerProbeReadProtocol(fam *fileaccesscore.FileAccessManager,
	reader *probeReadHandle) {
	proto := &probeReadProtocol{fam: fam, reader: reader}
	fam.RegisterProtocol(proto)
	fam.RegisterFAProtocol(&fileaccesscore.FAProtocol{Name: proto.Name()})
}

func newHLSProbeBackend() (*BackendSystem, *fileaccesscore.FileAccessManager,
	*mediacore.MediaPipe) {
	pm := propcore.NewPropManager()
	bs := NewBackendSystem(pm, nil, nil, nil)
	fam := fileaccesscore.NewFileAccessManager(pm, nil)
	fam.RegisterProtocols()
	bs.SetFileAccessManager(fam)
	return bs, fam, &mediacore.MediaPipe{Sys: bs.mediaSys}
}

func TestBeFilePlayvideoReturnsForShortBundle(t *testing.T) {
	bs, fam, mp := newHLSProbeBackend()
	playlist := []byte("#EXTM3U\n#EXTINF:1,\nsegment.ts\n")
	if err := fam.GetBundleManager().BundleRegisterFS("hls-test", ".", fstest.MapFS{
		"short.m3u8": &fstest.MapFile{Data: playlist},
	}); err != nil {
		t.Fatal(err)
	}
	url := "bundle://hls-test/short.m3u8"
	marker := new(byte)
	var received []byte
	bs.SetHLSPlayer(func(content []byte, _ string, _ *mediacore.MediaPipe,
		_, _ any, _ *VideoArgs) (any, error) {
		received = content
		return marker, nil
	})

	type result struct {
		value any
		err   error
	}
	done := make(chan result, 1)
	go func() {
		value, err := bs.BeFilePlayvideo(url, mp, nil, nil, &VideoArgs{
			Flags:        BackendVideoNoAudio,
			Mimetype:     "application/vnd.apple.mpegurl",
			CanonicalURL: url,
		})
		done <- result{value: value, err: err}
	}()

	select {
	case got := <-done:
		if got.err != nil {
			t.Fatal(got.err)
		}
		if got.value != marker {
			t.Fatal("BeFilePlayvideo did not return the fake HLS player's result")
		}
		if !bytes.Equal(received, playlist) {
			t.Fatalf("HLS callback received %q, want %q", received, playlist)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("BeFilePlayvideo did not return for a short bundle file")
	}
}

func TestBeFilePlayvideoRetainsBytesReturnedWithError(t *testing.T) {
	bs, fam, mp := newHLSProbeBackend()
	playlist := []byte("#EXTM3U\n#EXTINF:1,\nsegment.ts\n")
	split := len(playlist) / 2
	offset := 0
	reader := &probeReadHandle{read: func(buf []byte) (int, error) {
		end := len(playlist)
		err := io.EOF
		if offset < split {
			end = split
			err = nil
		}
		n := copy(buf, playlist[offset:end])
		offset += n
		return n, err
	}}
	registerProbeReadProtocol(fam, reader)

	url := "probe-read://file"
	marker := new(byte)
	var received []byte
	bs.SetHLSPlayer(func(content []byte, _ string, _ *mediacore.MediaPipe,
		_, _ any, _ *VideoArgs) (any, error) {
		received = content
		return marker, nil
	})

	result, err := bs.BeFilePlayvideo(url, mp, nil, nil, &VideoArgs{
		Flags:        BackendVideoNoAudio,
		Mimetype:     "application/vnd.apple.mpegurl",
		CanonicalURL: url,
	})
	if err != nil {
		t.Fatal(err)
	}
	if result != marker {
		t.Fatal("BeFilePlayvideo did not return the fake HLS player's result")
	}
	if reader.calls != 2 {
		t.Fatalf("FARead called %d times, want 2", reader.calls)
	}
	if !bytes.Equal(received, playlist) {
		t.Fatalf("HLS callback received %q, want %q", received, playlist)
	}
}

func TestBeFilePlayvideoHandlesNegativeReadCount(t *testing.T) {
	bs, fam, mp := newHLSProbeBackend()
	reader := &probeReadHandle{read: func([]byte) (int, error) {
		return -1, nil
	}}
	registerProbeReadProtocol(fam, reader)

	url := "probe-read://file"
	_, _ = bs.BeFilePlayvideo(url, mp, nil, nil, &VideoArgs{
		Flags:        BackendVideoNoAudio | BackendVideoNoSubtitleScan,
		Mimetype:     "video/mp4",
		CanonicalURL: url,
	})
	if reader.calls == 0 {
		t.Fatal("BeFilePlayvideo returned without reading the negative-count handle")
	}
	if reader.seekCalls != 2 {
		t.Fatalf("FASeek called %d times, want probe and rewind", reader.seekCalls)
	}
	if reader.invalidSeek {
		t.Fatal("FASeek used a nonzero offset or a whence other than io.SeekStart")
	}
}

func TestBeFilePlayvideoSendsCompleteLateHLSMaster(t *testing.T) {
	mediaLine := []byte("#EXT-X-MEDIA:TYPE=SUBTITLES,GROUP-ID=\"subs\",NAME=\"subtitle\",URI=\"sub.m3u8\"\n")
	playlist := append([]byte("#EXTM3U\n"), bytes.Repeat(mediaLine, 24)...)
	playlist = append(playlist, []byte("#EXT-X-STREAM-INF:BANDWIDTH=1000000\nvariant.m3u8\n")...)
	playlist = append(playlist, bytes.Repeat([]byte("# padding\n"), 500)...)
	at := bytes.Index(playlist, []byte("#EXT-X-STREAM-INF:"))
	if at <= 1023 || at >= 4096 || len(playlist) <= 4096 {
		t.Fatalf("test master: stream info at %d in %d bytes; want 1023 < offset < 4096 and complete playlist >4096", at, len(playlist))
	}

	path := filepath.Join(t.TempDir(), "late-master.m3u8")
	url := "file://" + path
	if err := os.WriteFile(path, playlist, 0o600); err != nil {
		t.Fatal(err)
	}

	bs, _, mp := newHLSProbeBackend()
	marker := new(byte)
	calls := 0
	var received []byte
	bs.SetHLSPlayer(func(content []byte, gotURL string, gotMP *mediacore.MediaPipe,
		_, _ any, _ *VideoArgs) (any, error) {
		calls++
		if gotURL != url {
			t.Errorf("HLS callback url = %q, want %q", gotURL, url)
		}
		if gotMP != mp {
			t.Error("HLS callback received a different media pipe")
		}
		received = content
		return marker, nil
	})

	result, err := bs.BeFilePlayvideo(url, mp, nil, nil, &VideoArgs{
		Flags:        BackendVideoNoAudio,
		Mimetype:     "application/vnd.apple.mpegurl",
		CanonicalURL: url,
	})
	if err != nil {
		t.Fatal(err)
	}
	if result != marker {
		t.Fatal("BeFilePlayvideo did not return the fake HLS player's result")
	}
	if calls != 1 {
		t.Fatalf("HLS callback called %d times, want 1", calls)
	}
	if !bytes.Equal(received, playlist) {
		t.Fatalf("HLS callback received %d bytes, want complete %d-byte playlist", len(received), len(playlist))
	}
}
