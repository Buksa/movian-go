package arch

import "testing"

// A thread that was already attached (FFmpeg attaches Go threads and keeps
// their JNIEnv) must stay attached when our thread body ends.
func TestAttachThreadDetachesOnlyItsOwnAttach(t *testing.T) {
	for _, attached := range []bool{false, true} {
		detached := false
		attachThread(func() bool { return attached }, func() { detached = true })()
		if detached != attached {
			t.Errorf("attach reported %v, detached = %v", attached, detached)
		}
	}
}
