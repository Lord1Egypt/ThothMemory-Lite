package capture

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"strings"
)

// processInfo reads /proc (also on Android).
func processInfo(_ context.Context, pid int) (name, started string, parent int, ok bool) {
	b, e := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if e != nil {
		return "", "", 0, false
	}
	// The name may contain spaces and parentheses: "PID (NAME) STATE PPID ...".
	open, end := strings.IndexByte(string(b), '('), strings.LastIndexByte(string(b), ')')
	if open < 0 || end < open {
		return "", "", 0, false
	}
	f := strings.Fields(string(b[end+1:]))
	if len(f) < 20 {
		return "", "", 0, false
	}
	parent, _ = strconv.Atoi(f[1])
	boot, _ := os.ReadFile("/proc/sys/kernel/random/boot_id")
	return string(b[open+1 : end]), fmt.Sprint(strings.TrimSpace(string(boot)), " ", pid, " ", f[19]), parent, true
}
