package runtime

import (
	"os"
	"path/filepath"
)

// heartbeatFile is the default file of core --demo-entry and of the watchdog.
const heartbeatFile = "var/heartbeat"

// writeHeartbeat replaces the file atomically so its modification time moves.
// Call it only after a complete, successful supervision cycle.
func writeHeartbeat(path string) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".heartbeat-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name()) // fails after the rename, as intended
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}
