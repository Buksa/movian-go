package addrfallback

import (
	"errors"
	"testing"
)

func TestNeedsFallback(t *testing.T) {
	denied := errors.New("netlinkrib: permission denied")
	tests := []struct {
		name       string
		goos       string
		interfaces int
		err        error
		want       bool
	}{
		{name: "Android enumeration denied", goos: "android", interfaces: 0, err: denied, want: true},
		{name: "Android empty interface list", goos: "android", interfaces: 0, want: true},
		{name: "Android interfaces found", goos: "android", interfaces: 2, want: false},
		{name: "other OS enumeration denied", goos: "linux", interfaces: 0, err: denied, want: false},
		{name: "other OS empty interface list", goos: "linux", interfaces: 0, want: false},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := NeedsFallback(test.goos, test.interfaces, test.err); got != test.want {
				t.Fatalf("NeedsFallback(%q, %d, %v) = %v, want %v",
					test.goos, test.interfaces, test.err, got, test.want)
			}
		})
	}
}
