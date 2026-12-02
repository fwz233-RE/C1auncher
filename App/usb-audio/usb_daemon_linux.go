//go:build linux

package main

func pauseUDCDaemons() (func() error, error) {
	// Keep the firmware recovery owner running while the temporary function is
	// replaced. It rebinds an empty UDC after FunctionFS resets ADB or MTP.
	return func() error { return nil }, nil
}
