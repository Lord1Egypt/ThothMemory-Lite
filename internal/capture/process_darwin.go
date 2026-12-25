package capture

import (
	"context"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
)

// processInfo asks ps, whose lstart is the start time to the second.
func processInfo(ctx context.Context, pid int) (name, started string, parent int, ok bool) {
	cmd := exec.CommandContext(ctx, "ps", "-o", "ppid=,lstart=,comm=", "-p", strconv.Itoa(pid))
	cmd.Env = []string{"LC_ALL=C", "PATH=/bin:/usr/bin"}
	b, e := cmd.Output()
	f := strings.Fields(string(b)) // PPID Thu Dec 24 15:30:00 2026 COMMAND
	if e != nil || len(f) < 7 {
		return "", "", 0, false
	}
	parent, e = strconv.Atoi(f[0])
	return strings.Join(f[6:], " "), fmt.Sprint(pid, " ", strings.Join(f[1:6], " ")), parent, e == nil
}
