package main

import (
	"errors"
	"sync"
)

type fastBWSession interface {
	drawFastBW(f frame, forceInitialWhite bool) error
	close() error
}

// displayController routes 1-bit frames to a persistent C1ancher epd session
// (FAST_BW differential fast refresh) when available, and automatically
// degrades to the kernel /dev/epaper_lcd path if the session is unavailable or
// fails mid-run.
type displayController struct {
	mu          sync.Mutex
	session     fastBWSession
	usedSession bool
	fallback    func(frame, bool) error
	onFallback  func()
	last        frame
	ready       bool
}

func newDisplayController(session fastBWSession, fallback func(frame, bool) error, onFallback func()) *displayController {
	return &displayController{
		session:     session,
		usedSession: session != nil,
		fallback:    fallback,
		onFallback:  onFallback,
	}
}

func (d *displayController) usingSession() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.session != nil
}

func (d *displayController) sessionEverUsed() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.usedSession
}

func (d *displayController) draw(f frame, full bool) error {
	d.mu.Lock()
	defer d.mu.Unlock()

	if d.ready && f == d.last && !full {
		return nil
	}
	if d.session != nil {
		forceWhite := full || !d.ready
		if err := d.session.drawFastBW(f, forceWhite); err == nil {
			d.last = f
			d.ready = true
			return nil
		}
		// Session failed mid-run: close it safely and fall back to kernel
		// /dev/epaper_lcd with a forced full refresh to resync 0x24/0x26 planes.
		sess := d.session
		d.session = nil
		_ = sess.close()
		d.ready = false
		if d.onFallback != nil {
			d.onFallback()
		}
		full = true
	}
	if d.fallback == nil {
		return errors.New("display fallback unavailable")
	}
	needFull := full || !d.ready
	if err := d.fallback(f, needFull); err != nil {
		return err
	}
	d.last = f
	d.ready = true
	return nil
}

func (d *displayController) close() {
	d.mu.Lock()
	sess := d.session
	d.session = nil
	d.mu.Unlock()
	if sess != nil {
		_ = sess.close()
	}
}
