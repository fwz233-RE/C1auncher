//go:build linux

package main

import (
	"os"
	"strconv"
	"strings"
	"syscall"
)

// requestDesktopOnExit is called only after an explicit application exit.
// Input failures and terminal disconnect signals must never reach this path.
func requestDesktopOnExit() {
	if os.Getenv("C1_C1ANCHER_TERMINAL") != "1" {
		return
	}
	parent := os.Getppid()
	data, err := os.ReadFile("/proc/" + strconv.Itoa(parent) + "/comm")
	if err != nil {
		return
	}
	name := strings.TrimSpace(string(data))
	if name != "bash" && name != "sh" {
		return
	}
	_ = syscall.Kill(parent, syscall.SIGKILL)
}
