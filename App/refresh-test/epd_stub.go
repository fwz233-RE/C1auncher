//go:build !linux || !mipsle

package main

import "errors"

func probeEPD() bool {
	return false
}

func openDeviceEPDSession(int, int) (epdSession, error) {
	return nil, errors.New("epd session requires C1-Slim Linux/MIPS")
}
