package operator

import (
	"net/http"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func TestShadowStatusRejectsFIFO(t *testing.T) {
	path := filepath.Join(t.TempDir(), "shadow.json")
	if err := unix.Mkfifo(path, 0600); err != nil {
		t.Fatal(err)
	}
	done := make(chan int, 1)
	go func() {
		_, code := shadowStatus(path, time.Now().UnixMilli())
		done <- code
	}()
	select {
	case code := <-done:
		if code != http.StatusServiceUnavailable {
			t.Fatalf("status: %d", code)
		}
	case <-time.After(time.Second):
		t.Fatal("reading status FIFO blocked")
	}
}
