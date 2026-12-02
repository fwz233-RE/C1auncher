//go:build !linux || !mipsle

package main

type devicePlatform struct{}

func openPlatform() (*devicePlatform, error)      { return &devicePlatform{}, nil }
func (p *devicePlatform) draw(frame, bool) error  { return nil }
func (p *devicePlatform) events() <-chan keyInput { return make(chan keyInput) }
func (p *devicePlatform) close()                  {}
