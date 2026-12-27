package bittorrent

import (
	"crypto/sha1"
	"testing"
	"time"

	"github.com/czz/movian-go/internal/asyncio"
)

func TestMetainfoLoadReadsAllPieces(t *testing.T) {
	for _, tc := range []struct {
		name    string
		size    int
		badPeer bool
	}{
		{name: "single-piece", size: 1},
		{name: "full-size-last-piece", size: 16384},
		{name: "two-full-size-pieces", size: 2 * 16384},
		{name: "three-pieces", size: 2*16384 + 37},
		{name: "oversized-peer-then-good", size: 1, badPeer: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			size := tc.size
			metadata := make([]byte, size)
			for i := range metadata {
				metadata[i] = byte(i*31 + 7)
			}
			hash := sha1.Sum(metadata)

			btg := NewBtGlobal(asyncio.NewAsyncIO())
			to := &Torrent{infoHash: hash}
			peers := []*Peer{{torrent: to, name: "fake", extUtMetadata: 1}}
			listInsertHead(&to.runningPeers.lhFirst, peers[0], peerRunningLink)

			var badPeer *Peer
			if tc.badPeer {
				peers[0].name = "good"
				badPeer = &Peer{torrent: to, name: "bad", extUtMetadata: 1}
				listInsertHead(&to.runningPeers.lhFirst, badPeer, peerRunningLink)
				peers = append([]*Peer{badPeer}, peers...)
			}

			done := make(chan struct {
				data []byte
				err  error
			}, 1)
			go func() {
				btg.mu.Lock()
				result, err := btg.metainfoLoad(to)
				btg.mu.Unlock()
				if result != nil {
					data := append([]byte(nil), result.C8()...)
					result.Release()
					done <- struct {
						data []byte
						err  error
					}{data, err}
					return
				}
				done <- struct {
					data []byte
					err  error
				}{nil, err}
			}()

			stopPeer := make(chan struct{})
			badPeerResponded := false
			go func() {
				ticker := time.NewTicker(time.Millisecond)
				defer ticker.Stop()
				for {
					select {
					case <-stopPeer:
						return
					case <-ticker.C:
						btg.mu.Lock()
						for _, peer := range peers {
							for mr := peer.metainfoRequests.lhFirst; mr != nil; mr = mr.mrPeerLinkNext {
								if mr.state != MRPendingSend || peer == badPeer && badPeerResponded {
									continue
								}
								mr.state = MRSent
								mr.totalSize = len(metadata)
								if peer == badPeer {
									mr.totalSize = maxMagnetMetadataSize + 1
									badPeerResponded = true
								}
								start := mr.piece * 16384
								end := min(start+16384, len(metadata))
								mr.data = metadata[start:end]
								mr.size = end - start
								mr.state = MRReceived
							}
						}
						btg.metainfoAvailable.Broadcast()
						btg.mu.Unlock()
					}
				}
			}()

			select {
			case result := <-done:
				close(stopPeer)
				if result.err != nil {
					t.Fatalf("metainfoLoad: %v", result.err)
				}
				if string(result.data) != string(metadata) {
					t.Fatalf("metainfoLoad returned %d bytes, want %d", len(result.data), len(metadata))
				}
				if badPeer != nil && badPeer.extUtMetadata != 0 {
					t.Fatal("oversized peer remained eligible")
				}
			case <-time.After(2 * time.Second):
				close(stopPeer)
				t.Fatal("metainfoLoad did not finish within 2 seconds")
			}
		})
	}
}
