//go:build unix

package transcode

import (
	"errors"
	"os/exec"
	"syscall"
	"testing"
	"time"
)

// TestLaunchReapsEncoderWhenSessionDiesAfterStart: a stop() landing between
// cmd.Start and launch's dead re-check must not leave the freshly started
// ffmpeg as a zombie — launch has to Wait it, not just Kill it.
func TestLaunchReapsEncoderWhenSessionDiesAfterStart(t *testing.T) {
	dir := t.TempDir()
	spec := &encodeSpec{dir: dir, inputURL: "http://127.0.0.1:1/source", encoder: "libx264", ffmpegPath: "true", vod: true}
	s := &HLSSession{Key: "dies-after-start", Dir: dir, spec: spec}

	var pid int
	afterFFmpegStart = func(sess *HLSSession, cmd *exec.Cmd) {
		pid = cmd.Process.Pid
		sess.mu.Lock()
		sess.dead = true
		sess.mu.Unlock()
	}
	t.Cleanup(func() { afterFFmpegStart = nil })

	if err := s.launch(0); !errors.Is(err, errSessionStopped) {
		t.Fatalf("launch err = %v, want errSessionStopped", err)
	}
	if pid == 0 {
		t.Fatal("hook did not observe a started ffmpeg")
	}
	deadline := time.Now().Add(3 * time.Second)
	for syscall.Kill(pid, 0) == nil {
		if time.Now().After(deadline) {
			t.Fatalf("ffmpeg pid %d was killed but never reaped (zombie left behind)", pid)
		}
		time.Sleep(10 * time.Millisecond)
	}
}
