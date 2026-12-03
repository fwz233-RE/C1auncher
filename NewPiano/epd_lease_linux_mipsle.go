//go:build linux && mipsle

package main

import (
	"os"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
)

// dupLeaseForChild duplicates C1_APP_LEASE_FD (or this process's own held lease
// fd when launched standalone outside c1pkg) so os/exec passes it to child fd 3
// with FD_CLOEXEC cleared while keeping the parent's lease fd intact.
func dupLeaseForChild(fallbackLeaseFD int) *os.File {
	leaseFD := -1
	if rawFD := strings.TrimSpace(os.Getenv("C1_APP_LEASE_FD")); rawFD != "" {
		if parsed, err := strconv.Atoi(rawFD); err == nil && parsed >= 0 {
			leaseFD = parsed
		}
	}
	if leaseFD < 0 && fallbackLeaseFD >= 0 {
		leaseFD = fallbackLeaseFD
	}
	if leaseFD < 0 {
		return nil
	}
	dupFD, err := unix.Dup(leaseFD)
	if err != nil {
		return nil
	}
	return os.NewFile(uintptr(dupFD), "c1-app-lease")
}
