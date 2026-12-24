//go:build !linux && !darwin

package capture

import "context"

// processInfo: command hooks are not installed on these systems.
func processInfo(context.Context, int) (name, started string, parent int, ok bool) {
	return "", "", 0, false
}
