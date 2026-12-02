//go:build !linux

package main

func pauseUDCDaemons() (func() error, error) { return func() error { return nil }, nil }
func reconnectUSBHost() error                { return nil }
