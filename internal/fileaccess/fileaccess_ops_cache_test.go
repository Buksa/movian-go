package fileaccess

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/czz/movian-go/internal/blobcache"
)

func TestFALoadReloadsSameLengthCorruptCacheWithoutETag(t *testing.T) {
	cachePath := t.TempDir()
	cacheSystem := blobcache.NewBlobcacheSystem(cachePath)
	if err := cacheSystem.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(cacheSystem.Fini)
	cache := cacheSystem.Cache()
	deadline := time.Now().Add(5 * time.Second)
	for !cache.IsRun() {
		if time.Now().After(deadline) {
			t.Fatal("blob cache did not enter the run state")
		}
		time.Sleep(10 * time.Millisecond)
	}

	body := []byte("#EXTM3U\n#EXTINF:1.0,\nsegment.ts\n")
	const etag = `"fixture-v1"`
	var requests, conditional atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.Header.Get("If-None-Match") != "" {
			conditional.Add(1)
			if r.Header.Get("If-None-Match") == etag {
				w.WriteHeader(http.StatusNotModified)
				return
			}
		}
		w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
		w.Header().Set("ETag", etag)
		w.Header().Set("Cache-Control", "max-age=0")
		w.Header().Set("Expires", time.Now().Add(-time.Hour).UTC().Format(http.TimeFormat))
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(body)
	}))
	t.Cleanup(server.Close)

	fam := NewFileAccessManager(nil, nil)
	fam.RegisterProtocols()
	fam.SetBlobCache(cache)
	url := server.URL + "/playlist.m3u8"
	args := &FALoadArgs{MinExpire: -2 * 60 * 60}
	first, err := FALoad2(fam, url, args)
	if err != nil {
		t.Fatal(err)
	}
	if first == nil || !bytes.Equal(first.Data[:first.Size], body) {
		t.Fatalf("first load returned %v, want original playlist", first)
	}

	filename := waitForCachedBody(t, cachePath, body)
	corrupt, err := os.ReadFile(filename)
	if err != nil {
		t.Fatal(err)
	}
	bodyOffset := len(corrupt) - len(body)
	corrupt[bodyOffset+len("#EXTM3U")] = 0
	if err := os.WriteFile(filename, corrupt, 0644); err != nil {
		t.Fatal(err)
	}

	second, err := FALoad2(fam, url, &FALoadArgs{MinExpire: -2 * 60 * 60})
	if err != nil {
		t.Fatal(err)
	}
	if second == nil || !bytes.Equal(second.Data[:second.Size], body) {
		t.Fatalf("reload returned %v, want intact playlist %q", second, body)
	}
	if got := requests.Load(); got != 2 {
		t.Errorf("HTTP request count = %d, want 2", got)
	}
	if got := conditional.Load(); got != 0 {
		t.Errorf("corrupt entry caused %d conditional requests, want none", got)
	}
}

func waitForCachedBody(t *testing.T, cachePath string, body []byte) string {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		var found string
		_ = filepath.WalkDir(filepath.Join(cachePath, "bc2"), func(path string, entry os.DirEntry, err error) error {
			if err != nil || entry.IsDir() || entry.Name() == "index.dat" {
				return nil
			}
			data, err := os.ReadFile(path)
			if err == nil && bytes.HasSuffix(data, body) {
				found = path
				return filepath.SkipAll
			}
			return nil
		})
		if found != "" {
			return found
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("cache file did not contain the loaded playlist")
	return ""
}
func TestFALoadServesUndamagedDiskCacheWithoutRequest(t *testing.T) {
	cachePath := t.TempDir()
	cacheSystem := blobcache.NewBlobcacheSystem(cachePath)
	if err := cacheSystem.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(cacheSystem.Fini)
	cache := cacheSystem.Cache()
	deadline := time.Now().Add(5 * time.Second)
	for !cache.IsRun() {
		if time.Now().After(deadline) {
			t.Fatal("blob cache did not enter the run state")
		}
		time.Sleep(10 * time.Millisecond)
	}

	body := []byte("#EXTM3U\n#EXT-X-ENDLIST\n")
	const etag = `"disk-hit"`
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.Header.Get("If-None-Match") == etag {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
		w.Header().Set("ETag", etag)
		w.Header().Set("Cache-Control", "max-age=86400")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(body)
	}))
	t.Cleanup(server.Close)

	fam := NewFileAccessManager(nil, nil)
	fam.RegisterProtocols()
	fam.SetBlobCache(cache)
	url := server.URL + "/playlist.m3u8"
	first, err := FALoad2(fam, url, &FALoadArgs{})
	if err != nil {
		t.Fatal(err)
	}
	if first == nil || !bytes.Equal(first.Data[:first.Size], body) {
		t.Fatal("first load did not return the playlist body")
	}
	waitForCachedBody(t, cachePath, body)

	second, err := FALoad2(fam, url, &FALoadArgs{})
	if err != nil {
		t.Fatal(err)
	}
	if second == nil || !bytes.Equal(second.Data[:second.Size], body) {
		t.Fatal("disk cache hit did not return the playlist body")
	}
	if got := requests.Load(); got != 1 {
		t.Errorf("HTTP request count = %d, want 1", got)
	}
}
