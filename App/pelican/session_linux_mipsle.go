//go:build linux && mipsle

package main

import (
	"os"
	"path/filepath"
	"strings"

	"c1device"
)

const defaultResponseTablePath = "/storage/c1/share/c1epd/pixel_response.bin"

func openEPDSession(respPath string) (epdSession, error) {
	return c1device.OpenEPDSession(c1device.EPDSessionOptions{
		ResponseTablePath: respPath,
		IdleTimeoutMs:     2000,
	})
}

func explicitResponseTablePath() string {
	return strings.TrimSpace(os.Getenv("C1_EPD_RESPONSE_TABLE"))
}

func detectResponseTablePath() string {
	candidates := []string{
		defaultResponseTablePath,
		filepath.Join("assets", "pixel_response.bin"),
	}
	for _, p := range candidates {
		if info, err := os.Stat(p); err == nil && info.Mode().IsRegular() {
			return p
		}
	}
	return ""
}
