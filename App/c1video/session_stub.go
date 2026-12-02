//go:build !linux || !mipsle

package main

import "fmt"

func openVideoSession(respPath string) (epdVideoSession, error) {
	return nil, fmt.Errorf("epd session unsupported on host (%s)", respPath)
}
