//go:build linux && mipsle

package main

import "c1device"

func openMusicEPDSession() epdSessionClient {
	session, err := c1device.OpenEPDSession(c1device.EPDSessionOptions{
		IdleTimeoutMs: 2000,
	})
	if err != nil {
		return nil
	}
	return session
}
