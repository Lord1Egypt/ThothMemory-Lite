package capture

import (
	"context"
	"fmt"
	"unsafe"

	"golang.org/x/sys/windows"
)

// processInfo reads the process list for the name and the parent. Windows
// keeps the ID of a parent that has exited and may give it to another program,
// so a parent that started after its child is not reported.
func processInfo(_ context.Context, pid int) (name, started string, parent int, ok bool) {
	start, ok := startTime(uint32(pid))
	if !ok {
		return "", "", 0, false
	}
	list, e := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if e != nil {
		return "", "", 0, false
	}
	defer windows.CloseHandle(list)
	p := windows.ProcessEntry32{}
	p.Size = uint32(unsafe.Sizeof(p))
	for e = windows.Process32First(list, &p); e == nil; e = windows.Process32Next(list, &p) {
		if p.ProcessID != uint32(pid) {
			continue
		}
		if t, ok := startTime(p.ParentProcessID); ok && t <= start {
			parent = int(p.ParentProcessID)
		}
		return windows.UTF16ToString(p.ExeFile[:]), fmt.Sprint(pid, " ", start), parent, true
	}
	return "", "", 0, false
}

func startTime(pid uint32) (int64, bool) {
	h, e := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if e != nil {
		return 0, false
	}
	defer windows.CloseHandle(h)
	var created, exited, kernel, user windows.Filetime
	if windows.GetProcessTimes(h, &created, &exited, &kernel, &user) != nil {
		return 0, false
	}
	return created.Nanoseconds(), true
}
