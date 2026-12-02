//go:build linux && mipsle

package main

import "c1device"

func openVideoSession(respPath string) (epdVideoSession, error) {
	return c1device.OpenEPDSession(c1device.EPDSessionOptions{
		ResponseTablePath: respPath,
		IdleTimeoutMs:     2000,
	})
}
