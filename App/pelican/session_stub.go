//go:build !linux || !mipsle

package main

import "fmt"

func openEPDSession(respPath string) (epdSession, error) {
	return nil, fmt.Errorf("epd session unsupported on host (%s)", respPath)
}

func explicitResponseTablePath() string {
	return ""
}

func detectResponseTablePath() string {
	return ""
}
