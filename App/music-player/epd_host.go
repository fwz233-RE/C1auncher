//go:build !linux || !mipsle

package main

func openMusicEPDSession() epdSessionClient {
	return nil
}
