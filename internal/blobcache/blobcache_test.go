package blobcache

import (
	"bytes"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/czz/movian-go/internal/misc"
)

func newRunningBlobCache(t *testing.T) *BlobCache {
	t.Helper()
	bc := &BlobCache{cachePath: t.TempDir(), state: bcStateRun}
	bc.cacheCond = sync.NewCond(&bc.cacheLock)
	return bc
}

func TestPutOwnsBufferBeforeLpGetMutatesIt(t *testing.T) {
	bc := newRunningBlobCache(t)
	const key = "playlist"
	original := []byte("#EXTM3U\n#EXTINF:1.0,\nsegment.ts\n")
	want := bytes.Clone(original)

	bc.Put(key, "", &Buf{Ptr: original, Size: len(original)}, 60, "", time.Time{}, 0)
	lp := original
	for misc.LpGet(&lp) != nil {
	}
	if !bytes.Contains(original, []byte{0}) {
		t.Fatal("LpGet did not mutate the input fixture")
	}

	got := bc.Get(key, "", 1, nil, nil, nil)
	if got == nil {
		t.Fatal("queued cache entry missing")
	}
	if !bytes.Equal(got.Ptr[:got.Size], want) {
		t.Fatalf("cached bytes changed with caller buffer: got %q, want %q", got.Ptr[:got.Size], want)
	}
}

func TestGetReturnsIndependentQueuedBuffers(t *testing.T) {
	bc := newRunningBlobCache(t)
	const key = "reader-ownership"
	want := []byte("immutable queued value")
	bc.Put(key, "", &Buf{Ptr: bytes.Clone(want), Size: len(want)}, 60, "", time.Time{}, 0)

	first := bc.Get(key, "", 0, nil, nil, nil)
	if first == nil {
		t.Fatal("first cache read missed")
	}
	first.Ptr[0] = 'X'

	second := bc.Get(key, "", 0, nil, nil, nil)
	if second == nil {
		t.Fatal("second cache read missed")
	}
	if !bytes.Equal(second.Ptr[:second.Size], want) {
		t.Fatalf("one reader changed bytes for another: got %q, want %q", second.Ptr[:second.Size], want)
	}
}

func TestGetDropsSameLengthCorruptionAndUpdatesAccounting(t *testing.T) {
	bc := newRunningBlobCache(t)
	const key = "corrupt-playlist"
	const contentType = "application/vnd.apple.mpegurl"
	body := []byte("#EXTM3U\n#EXTINF:1.0,\nsegment.ts\n")
	bc.Put(key, "", &Buf{Ptr: bytes.Clone(body), Size: len(body), ContentType: contentType}, 60, `"fixture-etag"`, time.Time{}, 0)

	if bc.flushQueueRemoveFirst() == nil {
		t.Fatal("Put did not queue an entry")
	}
	filename := bc.makeFilename(digestKey(key, ""), true)
	fileData := append([]byte(contentType), body...)
	fileData[len(contentType)+len("#EXTM3U")] = 0
	if err := os.WriteFile(filename, fileData, 0644); err != nil {
		t.Fatal(err)
	}

	var etag string
	got := bc.Get(key, "", 1, nil, &etag, nil)
	if got != nil {
		t.Errorf("same-length corrupt cache entry was returned: %q", got.Ptr[:got.Size])
	}
	if etag != "" {
		t.Errorf("invalid entry exposed stale ETag %q", etag)
	}
	if bc.currentCacheSize != 0 {
		t.Errorf("dropped entry left cache accounting at %d bytes, want 0", bc.currentCacheSize)
	}
	if bc.lookupItem(digestKey(key, "")) != nil {
		t.Error("invalid entry remains in cache index")
	}
	if _, err := os.Stat(filepath.Clean(filename)); !os.IsNotExist(err) {
		t.Errorf("invalid cache file was not removed: stat error %v", err)
	}
}
func TestDropItemRemovesQueuedWritesForKey(t *testing.T) {
	bc := newRunningBlobCache(t)
	bc.flushQueueTailInsert(&blobcacheFlush{bfKeyHash: 1, bfBuf: &Buf{Ptr: []byte("keep"), Size: 4}})
	bc.flushQueueTailInsert(&blobcacheFlush{bfKeyHash: 2, bfBuf: &Buf{Ptr: []byte("drop"), Size: 4}})
	bc.flushQueueTailInsert(&blobcacheFlush{bfKeyHash: 1, bfBuf: &Buf{Ptr: []byte("keep"), Size: 4}})

	bc.flushQueueRemoveKey(1)

	if bc.flushQueueHead == nil || bc.flushQueueTail != bc.flushQueueHead {
		t.Fatal("removing a key did not preserve exactly the unrelated queued write")
	}
	if bc.flushQueueHead.bfKeyHash != 2 || bc.flushQueueHead.bfLink != nil {
		t.Fatalf("remaining queue is malformed: %+v", bc.flushQueueHead)
	}
}
