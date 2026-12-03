package main

import (
	"fmt"
	"image"
	"os"
	"os/signal"
	"path/filepath"
	"runtime/debug"
	"syscall"
	"time"

	"c1device"
)

var version = "dev"

type epdVideoSession interface {
	DrawStaticGray32(c1device.Gray32Frame, c1device.GrayOptions) error
	DrawFastBW(c1device.Frame, bool) error
	BeginDynamic(bool) error
	DrawDynamicFrame(c1device.Gray32Frame, uint32) error
	EndDynamic() error
	Close() error
}

func defaultVideoRoots() []string {
	if custom := os.Getenv("C1_VIDEO_DIR"); custom != "" {
		return []string{custom}
	}
	return []string{"/storage/c1-video", "/storage/mtp/Video"}
}

func resolveResponseTablePath() string {
	if custom := os.Getenv("C1_EPD_RESPONSE_TABLE"); custom != "" {
		return custom
	}
	candidates := []string{
		filepath.Join("assets", "pixel_response.bin"),
		"/storage/c1/share/c1epd/pixel_response.bin",
	}
	for _, p := range candidates {
		if info, err := os.Stat(p); err == nil && info.Mode().IsRegular() {
			return p
		}
	}
	return "/storage/c1/share/c1epd/pixel_response.bin"
}

func renderVideoList(items []VideoItem, selected int, notice string, face *c1device.Face) c1device.Frame {
	canvas := c1device.NewCanvas()
	canvas.DrawText(face, 8, 2, "灰阶视频")
	canvas.DrawTextRight(face, 288, 2, fmt.Sprintf("%d 个", len(items)))
	canvas.DrawLine(8, 22, 287, 22)

	if len(items) == 0 {
		canvas.DrawTextCentered(face, 148, 56, "未找到 .c1v 视频文件")
		canvas.DrawTextCentered(face, 148, 78, "请放入 /storage/mtp/Video")
	} else {
		const pageSize = 5
		start := 0
		if selected >= pageSize {
			start = selected - pageSize + 1
		}
		for row := 0; row < pageSize && start+row < len(items); row++ {
			idx := start + row
			top := 26 + row*20
			rect := image.Rect(8, top, 288, top+19)
			name := items[idx].Name
			if idx == selected {
				canvas.DrawText(face, 12, top+1, name)
				canvas.InvertRect(rect)
			} else {
				canvas.DrawText(face, 12, top+1, name)
			}
		}
	}

	canvas.DrawLine(8, 128, 287, 128)
	footer := "方向选片 OK播放 返回退出"
	if notice != "" {
		footer = notice
	}
	canvas.DrawText(face, 8, 132, footer)
	return canvas.Frame(128)
}

func renderBlockedMessage(title, line1, line2 string, face *c1device.Face) c1device.Frame {
	canvas := c1device.NewCanvas()
	canvas.DrawText(face, 8, 2, title)
	canvas.DrawLine(8, 22, 287, 22)
	canvas.DrawTextCentered(face, 148, 52, line1)
	canvas.DrawTextCentered(face, 148, 76, line2)
	canvas.DrawLine(8, 128, 287, 128)
	canvas.DrawText(face, 8, 132, "按返回键退出")
	return canvas.Frame(128)
}

func waitForBack(platform c1device.Platform, done <-chan struct{}) {
	for {
		select {
		case <-done:
			return
		case ev, ok := <-platform.Events():
			if !ok || ev.Key == c1device.KeyBack {
				return
			}
		}
	}
}

func playVideo(path string, session epdVideoSession, platform c1device.Platform, done <-chan struct{}) error {
	reader, err := OpenC1V(path)
	if err != nil {
		return err
	}
	defer reader.Close()

	if err := session.BeginDynamic(true); err != nil {
		return err
	}
	defer func() {
		_ = session.EndDynamic()
	}()

	var frame c1device.Gray32Frame
	var idx uint32
	paused := false
	for {
		select {
		case <-done:
			return nil
		default:
		}

		// Drain pending input events without blocking 30fps playback.
	drain:
		for {
			select {
			case ev, ok := <-platform.Events():
				if !ok {
					return nil
				}
				switch ev.Key {
				case c1device.KeyBack:
					return nil
				case c1device.KeyOK, c1device.KeyPause:
					if ev.Repeat {
						continue
					}
					if !paused {
						paused = true
						_ = session.EndDynamic()
						cur := idx
						if cur > 0 {
							cur--
						}
						if err := reader.ReadFrame(cur, &frame); err == nil {
							_ = session.DrawStaticGray32(frame, c1device.GrayOptions{Clear: c1device.GrayClearFastWhite})
						}
					} else {
						paused = false
						if err := session.BeginDynamic(false); err != nil {
							return err
						}
					}
				case c1device.KeyLeft:
					idx = clampSeek(idx, -150, reader.Frames)
					if paused {
						if err := reader.ReadFrame(idx, &frame); err == nil {
							_ = session.DrawStaticGray32(frame, c1device.GrayOptions{Clear: c1device.GrayClearFastWhite})
						}
					}
				case c1device.KeyRight:
					idx = clampSeek(idx, 150, reader.Frames)
					if paused {
						if err := reader.ReadFrame(idx, &frame); err == nil {
							_ = session.DrawStaticGray32(frame, c1device.GrayOptions{Clear: c1device.GrayClearFastWhite})
						}
					}
				}
			default:
				break drain
			}
		}

		if paused {
			select {
			case <-done:
				return nil
			case <-time.After(40 * time.Millisecond):
			}
			continue
		}

		if idx >= reader.Frames {
			idx = 0
		}
		if err := reader.ReadFrame(idx, &frame); err != nil {
			return err
		}
		idx++
		if err := session.DrawDynamicFrame(frame, 0); err != nil {
			return err
		}
	}
}

func main() {
	if len(os.Args) == 2 && os.Args[1] == "--version" {
		fmt.Printf("c1video %s\n", version)
		return
	}
	debug.SetMemoryLimit(16 << 20)
	debug.SetGCPercent(50)
	if err := run(); err != nil {
		fmt.Fprintf(os.Stderr, "c1video: %v\n", err)
		os.Exit(1)
	}
}

func run() error {
	fontPath := os.Getenv("C1_FONT_PATH")
	if fontPath == "" {
		fontPath = filepath.Join("assets", "MiSans-Normal.ttf")
	}
	fontData, err := os.ReadFile(fontPath)
	if err != nil {
		return fmt.Errorf("read font: %w", err)
	}
	tf, err := c1device.ParseTypeface(fontData)
	if err != nil {
		return err
	}
	face, err := tf.NewFace(16)
	if err != nil {
		return err
	}
	defer face.Close()

	platform, err := c1device.OpenPlatform()
	if err != nil {
		return err
	}
	defer platform.Close()
	defer c1device.ReturnToDesktop()

	sigCh := make(chan os.Signal, 2)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP)
	done := make(chan struct{})
	go func() {
		<-sigCh
		close(done)
	}()

	gp, ok := platform.(c1device.Gray32Platform)
	if !ok || !gp.SupportsGray32() {
		_ = platform.Draw(renderBlockedMessage("灰阶视频", "请先更新系统核心", "需 C1ancher 2.10.0+", face), true)
		waitForBack(platform, done)
		return nil
	}

	respPath := resolveResponseTablePath()
	session, err := openVideoSession(respPath)
	if err != nil {
		_ = platform.Draw(renderBlockedMessage("灰阶视频", "响应表缺失或校验失败", "请检查 assets/pixel_response.bin", face), true)
		waitForBack(platform, done)
		return nil
	}
	defer session.Close()

	items := scanVideoDirectories(defaultVideoRoots())
	selected := 0
	notice := ""
	firstDraw := true
	drawList := func() error {
		frame := renderVideoList(items, selected, notice, face)
		err := session.DrawFastBW(frame, firstDraw)
		firstDraw = false
		return err
	}
	if err := drawList(); err != nil {
		return err
	}

	for {
		select {
		case <-done:
			return nil
		case ev, ok := <-platform.Events():
			if !ok {
				return nil
			}
			notice = ""
			switch ev.Key {
			case c1device.KeyBack:
				return nil
			case c1device.KeyUp, c1device.KeyLeft:
				if len(items) > 0 {
					selected = (selected + len(items) - 1) % len(items)
				}
			case c1device.KeyDown, c1device.KeyRight:
				if len(items) > 0 {
					selected = (selected + 1) % len(items)
				}
			case c1device.KeyOK:
				if len(items) > 0 && selected < len(items) {
					if err := playVideo(items[selected].Path, session, platform, done); err != nil {
						notice = "播放失败，请检查文件"
						fmt.Fprintf(os.Stderr, "play: %v\n", err)
					}
					firstDraw = true
				}
			case c1device.KeyRune:
				if ev.Rune == 'r' || ev.Rune == 'R' {
					items = scanVideoDirectories(defaultVideoRoots())
					if selected >= len(items) {
						selected = 0
					}
				}
			default:
				continue
			}
			if err := drawList(); err != nil {
				return err
			}
		}
	}
}
