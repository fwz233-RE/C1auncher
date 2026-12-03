//go:build !linux || !mipsle

package main

import "os"

func dupLeaseForChild(int) *os.File { return nil }
