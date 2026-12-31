package bittorrent

import (
	"context"
	"errors"
	"io"
	"math"
	"runtime"
	"sync"
	"testing"
	"time"

	"github.com/czz/movian-go/internal/asyncio"
	facore "github.com/czz/movian-go/internal/fileaccess"
)

func newTorrentReadTestHandle(cancelled, hashComputed bool) *facore.Handle {
	btg := &BtGlobal{}
	btg.pieceVerified = sync.NewCond(&btg.mu)
	to := &Torrent{
		pieceLength: 3,
		numPieces:   1,
		totalLength: 3,
	}
	tp := &TorrentPiece{
		index:        0,
		pieceLength:  3,
		data:         []byte("abc"),
		hashComputed: hashComputed,
		deadline:     math.MaxInt64,
	}
	to.activePieces.tqFirst = tp
	to.activePieces.tqLast = &tp.linkNext
	tp.linkPrev = &to.activePieces.tqFirst
	tfh := &TorrentFh{
		btg:       btg,
		file:      &TorrentFile{torrent: to, size: 3},
		deadline:  math.MaxInt64,
		cancelled: cancelled,
	}
	return facore.NewHandle(nil, nil, "torrentfile://test", tfh, nil, tfh, nil)
}

func TestCancelledTorrentReadReturnsErrorWithoutMovingPosition(t *testing.T) {
	fh := newTorrentReadTestHandle(true, true)
	buf := make([]byte, 3)

	n, err := fh.Read(buf)
	if n != 0 || !errors.Is(err, context.Canceled) {
		t.Fatalf("Read() = (%d, %v), want (0, context.Canceled)", n, err)
	}
	if pos, err := fh.Seek(0, io.SeekCurrent); err != nil || pos != 0 {
		t.Fatalf("position after cancelled read = (%d, %v), want (0, nil)", pos, err)
	}
}

func TestCancelledTorrentReadFullReturnsErrorWithoutPanic(t *testing.T) {
	fh := newTorrentReadTestHandle(true, true)
	buf := make([]byte, 3)

	n, err := io.ReadFull(fh, buf)
	if n != 0 || !errors.Is(err, context.Canceled) {
		t.Fatalf("io.ReadFull() = (%d, %v), want (0, context.Canceled)", n, err)
	}
	if pos, err := fh.Seek(0, io.SeekCurrent); err != nil || pos != 0 {
		t.Fatalf("position after cancelled read = (%d, %v), want (0, nil)", pos, err)
	}
}

func TestTorrentReadCancelledDuringWait(t *testing.T) {
	fh := newTorrentReadTestHandle(false, false)
	tfh := fh.Reader().(*TorrentFh)
	tfh.fpos = 1
	tfh.btg.aio = asyncio.NewAsyncIO()

	type readResult struct {
		n   int
		err error
	}
	result := make(chan readResult, 1)
	started := make(chan struct{})
	go func() {
		close(started)
		n, err := fh.Read(make([]byte, 2))
		result <- readResult{n: n, err: err}
	}()
	<-started

	deadline := time.NewTimer(5 * time.Second)
	defer deadline.Stop()
	for {
		tfh.btg.mu.Lock()
		linked := tfh.file.torrent.activePieces.tqFirst.activeFh.lhFirst == tfh
		tfh.btg.mu.Unlock()
		if linked {
			break
		}
		select {
		case <-deadline.C:
			t.Fatal("Read did not link the handle to the active piece")
		default:
			runtime.Gosched()
		}
	}

	tfh.btg.torrentCancel(tfh)
	select {
	case got := <-result:
		if got.n != 0 || !errors.Is(got.err, context.Canceled) {
			t.Fatalf("Read() = (%d, %v), want (0, context.Canceled)", got.n, got.err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Read did not return after torrentCancel")
	}
	if pos, err := fh.Seek(0, io.SeekCurrent); err != nil || pos != 1 {
		t.Fatalf("position after cancelled read = (%d, %v), want (1, nil)", pos, err)
	}
}

func TestTorrentReadAndEOF(t *testing.T) {
	fh := newTorrentReadTestHandle(false, true)
	buf := make([]byte, 3)

	n, err := fh.Read(buf)
	if n != len(buf) || err != nil || string(buf) != "abc" {
		t.Fatalf("Read() = (%d, %v, %q), want (3, nil, %q)", n, err, buf, "abc")
	}
	n, err = fh.Read(buf)
	if n != 0 || !errors.Is(err, io.EOF) {
		t.Fatalf("Read() at EOF = (%d, %v), want (0, EOF)", n, err)
	}
}
