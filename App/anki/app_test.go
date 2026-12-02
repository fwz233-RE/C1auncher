package main

import (
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"c1device"
)

func ankiTestFaces(t *testing.T) (*c1device.Face, *c1device.Face) {
	t.Helper()
	uiFace, err := newAnkiFace(false)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { uiFace.Close() })
	bodyFace, err := newAnkiFace(true)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { bodyFace.Close() })
	return uiFace, bodyFace
}

func writeAnkiPreview(t *testing.T, name string, frame c1device.Frame) {
	t.Helper()
	dir := os.Getenv("C1_UI_PREVIEW_DIR")
	if dir == "" {
		return
	}
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	img := image.NewGray(image.Rect(0, 0, c1device.DisplayWidth, c1device.DisplayHeight))
	for y := 0; y < c1device.DisplayHeight; y++ {
		for x := 0; x < c1device.DisplayWidth; x++ {
			black := frame[(y/8)*c1device.DisplayWidth+x]&(0x80>>uint(y&7)) != 0
			if black {
				img.SetGray(x, y, color.Gray{Y: 0})
			} else {
				img.SetGray(x, y, color.Gray{Y: 255})
			}
		}
	}
	f, err := os.Create(filepath.Join(dir, name+".png"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, img); err != nil {
		t.Fatal(err)
	}
}

func TestAnkiAppFullFlowAndPreviews(t *testing.T) {
	decksDir := t.TempDir()
	homeDir := t.TempDir()

	sampleDeck := strings.Join([]string{
		"#separator:tab",
		"#html:false",
		"abandon\t/əˈbændən/\tv. 放弃；抛弃\tHe decided to abandon the old plan and try a new approach.",
		"ephemeral\t/ɪˈfemərəl/\tadj. 短暂的；朝生暮死的\tFame in the digital age is often ephemeral.",
	}, "\n")
	if err := os.WriteFile(filepath.Join(decksDir, "考研核心词.txt"), []byte(sampleDeck), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(decksDir, "JLPT-N2.tsv"), []byte("諦める\tあきらめる\tv. 放弃，断念\n"), 0644); err != nil {
		t.Fatal(err)
	}

	uiFace, bodyFace := ankiTestFaces(t)
	store := StateStore{Dir: homeDir}
	app, err := newAnkiApp(decksDir, store, uiFace, bodyFace)
	if err != nil {
		t.Fatal(err)
	}
	fixedNow := time.Date(2026, 12, 2, 16, 0, 0, 0, time.Local)
	app.nowFunc = func() time.Time { return fixedNow }
	if err := app.rescanDecks(); err != nil {
		t.Fatal(err)
	}

	// Verify footer hints fit cleanly within 292px.
	for _, hint := range []string{
		"←退出  ↑↓选择  OK学习  R刷新",
		"←退出  OK扫描  R刷新",
		"←牌组  OK显示答案  O设置",
		"←牌组  OK翻面  Z撤销  O设置",
		"←牌组  O牌组设置",
		"←返回  ↑↓选择  OK/→修改",
	} {
		if w := uiFace.Measure(hint); w > 292 {
			t.Fatalf("footer %q overflows screen width: %dpx", hint, w)
		}
	}

	writeAnkiPreview(t, "01-deck-list", app.render())

	// Select second deck (考研核心词.txt sorts after JLPT-N2.tsv).
	app.handleEvent(c1device.Event{Key: c1device.KeyDown})
	app.handleEvent(c1device.Event{Key: c1device.KeyOK})
	if app.view != viewStudy || app.currentCardIdx != 0 {
		t.Fatalf("expected study view card 0, got view=%d idx=%d", app.view, app.currentCardIdx)
	}
	writeAnkiPreview(t, "02-card-front", app.render())

	// Reveal back side.
	app.handleEvent(c1device.Event{Key: c1device.KeyOK})
	if !app.revealed {
		t.Fatal("expected answer revealed")
	}
	writeAnkiPreview(t, "03-card-back", app.render())

	// Rate Easy using Q/W/E/R shortcut ('r' = Easy).
	app.handleEvent(c1device.Event{Key: c1device.KeyRune, Rune: 'r'})
	if app.currentCardIdx != 1 || app.revealed {
		t.Fatalf("expected move to card 1 front, got idx=%d revealed=%v", app.currentCardIdx, app.revealed)
	}

	// Undo with 'z' restores card 0.
	app.handleEvent(c1device.Event{Key: c1device.KeyRune, Rune: 'z'})
	if app.currentCardIdx != 0 || app.activeState.NewStudiedToday != 0 {
		t.Fatalf("undo failed: idx=%d newToday=%d", app.currentCardIdx, app.activeState.NewStudiedToday)
	}

	// Open settings with 'o', toggle front cols & swap front/back.
	app.handleEvent(c1device.Event{Key: c1device.KeyRune, Rune: 'o'})
	if app.view != viewSettings {
		t.Fatalf("expected settings view, got %d", app.view)
	}
	writeAnkiPreview(t, "04-settings", app.render())

	app.handleEvent(c1device.Event{Key: c1device.KeyDown}) // row 1 review limit
	app.handleEvent(c1device.Event{Key: c1device.KeyDown}) // row 2 front cols
	app.handleEvent(c1device.Event{Key: c1device.KeyRight})
	if app.activeState.Settings.FrontColCount != 2 {
		t.Fatalf("expected front cols 2, got %d", app.activeState.Settings.FrontColCount)
	}
	app.handleEvent(c1device.Event{Key: c1device.KeyBack})
	if app.view != viewStudy {
		t.Fatalf("expected return to study view, got %d", app.view)
	}

	// Finish both cards with Easy.
	app.handleEvent(c1device.Event{Key: c1device.KeyOK})
	app.handleEvent(c1device.Event{Key: c1device.KeyRune, Rune: '4'})
	app.handleEvent(c1device.Event{Key: c1device.KeyOK})
	app.handleEvent(c1device.Event{Key: c1device.KeyRight}) // Good -> Easy
	app.handleEvent(c1device.Event{Key: c1device.KeyOK})
	if app.currentCardIdx != -1 {
		t.Fatalf("expected queue complete, got idx=%d", app.currentCardIdx)
	}
	writeAnkiPreview(t, "05-done", app.render())

	// Persist and verify reload preserves review progress.
	if err := app.saveProgress(); err != nil {
		t.Fatal(err)
	}
	reloaded, err := store.LoadDeckState(app.activeFile.Key, app.activeFile.Name, fixedNow)
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.NewStudiedToday != 2 || reloaded.Settings.FrontColCount != 2 {
		t.Fatalf("reloaded state mismatch: %+v", reloaded)
	}
	if len(reloaded.Cards) != 2 {
		t.Fatalf("expected 2 persisted cards, got %d", len(reloaded.Cards))
	}
}

func TestAnkiEmptyDecksView(t *testing.T) {
	uiFace, bodyFace := ankiTestFaces(t)
	app, err := newAnkiApp(t.TempDir(), StateStore{Dir: t.TempDir()}, uiFace, bodyFace)
	if err != nil {
		t.Fatal(err)
	}
	writeAnkiPreview(t, "00-empty", app.render())
	if !app.handleEvent(c1device.Event{Key: c1device.KeyBack}) {
		t.Fatal("Back on deck list should request exit")
	}
}

func TestIPAGlyphsMerged(t *testing.T) {
	face, err := newAnkiFace(false)
	if err != nil {
		t.Fatal(err)
	}
	defer face.Close()
	cFallback := c1device.NewCanvas()
	cFallback.DrawText(face, 0, 0, "\uFFFD")
	fFallback := cFallback.Frame(128)
	for _, r := range []rune{'ə', 'ˈ', 'ˌ', 'ː', 'ɪ', 'ʊ', 'ʌ', 'ɑ', 'ɔ', 'ɒ', 'ɜ', 'ʃ', 'ʒ', 'θ', 'ɡ', 'ɛ', 'ɹ'} {
		c := c1device.NewCanvas()
		c.DrawText(face, 0, 0, string(r))
		if c.Frame(128) == fFallback {
			t.Fatalf("IPA glyph %q (U+%04X) fell back to replacement glyph", r, r)
		}
	}
}
