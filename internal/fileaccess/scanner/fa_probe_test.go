package scanner

import "testing"

func TestIsHLSPlaylistPreservesExistingM3USemantics(t *testing.T) {
	tests := []struct {
		name string
		data []byte
		want bool
	}{
		{name: "master playlist", data: []byte("#EXTM3U\n#EXT-X-STREAM-INF:BANDWIDTH=1000000\nvariant.m3u8\n"), want: true},
		{name: "EXTINF-only M3U retains existing behavior", data: []byte("#EXTM3U\n#EXTINF:6,\nsong.mp3\n"), want: true},
		{name: "ordinary file", data: []byte("not a playlist"), want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := IsHLSPlaylist(tt.data); got != tt.want {
				t.Fatalf("IsHLSPlaylist() = %v, want %v", got, tt.want)
			}
		})
	}
}
