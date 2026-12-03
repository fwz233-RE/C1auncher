package main

import (
	"errors"
	"strings"
	"time"
)

const gray32Bytes = width * height

type gray32Frame [gray32Bytes]byte

type grayClearMode uint16

const (
	grayClearNative    grayClearMode = 0
	grayClearFastWhite grayClearMode = 1
	grayClearNone      grayClearMode = 2
)

func (m grayClearMode) String() string {
	switch m {
	case grayClearFastWhite:
		return "FAST"
	case grayClearNone:
		return "NONE"
	default:
		return "NATIVE"
	}
}

func (m grayClearMode) csvName() string {
	switch m {
	case grayClearFastWhite:
		return "fast"
	case grayClearNone:
		return "none"
	default:
		return "native"
	}
}

func parseGrayClearMode(v string) (grayClearMode, error) {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "", "fast":
		return grayClearFastWhite, nil
	case "native":
		return grayClearNative, nil
	default:
		return grayClearFastWhite, errors.New("clear must be fast or native")
	}
}

type backend int

const (
	backendKernel backend = iota
	backendFastBW
	backendGray32
	backendDyn32
	backendCount
)

var backendNames = [...]string{"KERNEL", "FAST_BW", "GRAY32", "DYN32"}

func (b backend) String() string {
	if b < 0 || b >= backendCount {
		return "KERNEL"
	}
	return backendNames[b]
}

func (b backend) isEPD() bool {
	return b != backendKernel
}

func (b backend) isGray() bool {
	return b == backendGray32 || b == backendDyn32
}

func (b backend) minInterval() time.Duration {
	if b == backendFastBW || b == backendDyn32 {
		return 33 * time.Millisecond
	}
	return 100 * time.Millisecond
}

func (b backend) maxInterval() time.Duration {
	if b == backendDyn32 {
		// Stay safely under C1ancher epd session's 2000ms HV idle timeout.
		return time.Second
	}
	return 2 * time.Second
}

func parseBackend(v string) (backend, error) {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "", "kernel":
		return backendKernel, nil
	case "fast_bw", "fast-bw", "fastbw":
		return backendFastBW, nil
	case "gray32", "static_gray32", "static-gray32":
		return backendGray32, nil
	case "dyn32", "dynamic", "dyn":
		return backendDyn32, nil
	default:
		return backendKernel, errors.New("backend must be kernel, fast_bw, gray32, or dyn32")
	}
}

type epdSession interface {
	DrawStaticGray32(ranks gray32Frame, clear grayClearMode) error
	DrawFastBW(f frame, forceInitialWhite bool) error
	BeginDynamic(nativeClear bool) error
	DrawDynamicFrame(ranks gray32Frame, targetDelayUs uint32) error
	EndDynamic() error
	Close() error
}
