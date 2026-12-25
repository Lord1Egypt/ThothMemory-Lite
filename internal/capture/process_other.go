//go:build !linux && !darwin && !windows

package capture

import "context"

// processInfo: Lite is not built for these systems.
func processInfo(context.Context, int) (name, started string, parent int, ok bool) {
	return "", "", 0, false
}
