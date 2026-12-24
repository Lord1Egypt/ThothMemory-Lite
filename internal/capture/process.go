package capture

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"path/filepath"
	"strings"
)

// shells run hook commands for clients and are not the client themselves.
var shells = map[string]bool{"sh": true, "bash": true, "dash": true, "zsh": true, "fish": true, "ksh": true, "ash": true, "busybox": true, "cmd": true, "powershell": true, "pwsh": true}

// ClientProcess identifies the client program that started this one through
// its parent pid: a hook runs under a shell of the client, a server directly.
// It is a hash of the program's process ID and start time, which no two
// programs share, or "" where the system does not say.
func ClientProcess(ctx context.Context, pid int) string {
	for i := 0; i < 8 && pid > 1; i++ {
		name, started, parent, ok := processInfo(ctx, pid)
		if !ok {
			return ""
		}
		if !shells[strings.TrimSuffix(strings.ToLower(strings.TrimPrefix(filepath.Base(name), "-")), ".exe")] {
			h := sha256.Sum256([]byte("process\x00" + started))
			return hex.EncodeToString(h[:16])
		}
		pid = parent
	}
	return ""
}
