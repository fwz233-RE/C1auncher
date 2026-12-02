package main

import (
	"fmt"
	"image"
	"strings"
	"time"

	"c1device"
)

type viewMode uint8

const (
	viewDeckList viewMode = iota
	viewStudy
	viewSettings
)

const (
	headerBottomY = 18
	bodyTopY      = 21
	bodyBottomY   = 132
	footerLineY   = 134
	footerTextY   = 136
	listRowHeight = 22
	listVisible   = 5
	bodyLineStep  = 18
	bodyVisible   = 6
)

var (
	newLimitPresets    = []int{5, 10, 15, 20, 30, 50, 100, -1}
	reviewLimitPresets = []int{50, 100, 200, 500, -1}
)

type deckRow struct {
	file   DeckFile
	counts QueueCounts
	hasCnt bool
}

type undoSnapshot struct {
	valid              bool
	cardIndex          int
	cardID             string
	hadPrev            bool
	prevProgress       CardProgress
	newStudiedToday    int
	reviewStudiedToday int
}

type ankiApp struct {
	decksDir string
	store    StateStore
	uiFace   *c1device.Face
	bodyFace *c1device.Face
	nowFunc  func() time.Time

	view        viewMode
	decks       []deckRow
	deckPick    int
	deckTop     int
	summaries   map[string]DeckSummary
	message     string
	forceFull   bool
	dirty       bool

	activeFile     DeckFile
	activeDeck     *ParsedDeck
	activeState    *DeckState
	currentCardIdx int
	nextWaitDue    time.Time
	revealed       bool
	selectedRating int // 0..3 corresponding to Again/Hard/Good/Easy
	scrollLine     int
	undo           undoSnapshot

	settingPick   int
	confirmReset  bool
}

func newAnkiApp(decksDir string, store StateStore, uiFace, bodyFace *c1device.Face) (*ankiApp, error) {
	app := &ankiApp{
		decksDir:       decksDir,
		store:          store,
		uiFace:         uiFace,
		bodyFace:       bodyFace,
		nowFunc:        time.Now,
		view:           viewDeckList,
		summaries:      store.LoadSummaries(),
		currentCardIdx: -1,
		selectedRating: 2, // default to Good (良)
	}
	if err := app.rescanDecks(); err != nil {
		return nil, err
	}
	return app, nil
}

func (a *ankiApp) now() time.Time {
	if a.nowFunc != nil {
		return a.nowFunc()
	}
	return time.Now()
}

func (a *ankiApp) rescanDecks() error {
	files, err := scanDeckFiles(a.decksDir)
	if err != nil {
		return err
	}
	now := a.now()
	rows := make([]deckRow, 0, len(files))
	summaryDirty := false
	for _, f := range files {
		row := deckRow{file: f}
		summary, ok := a.summaries[f.Key]
		total := 0
		if ok && summary.Size == f.Size && summary.ModUnix == f.ModTime.Unix() {
			total = summary.Total
		} else {
			if parsed, perr := loadDeckFile(f.Path); perr == nil {
				total = len(parsed.Cards)
				a.summaries[f.Key] = DeckSummary{
					Key:     f.Key,
					Size:    f.Size,
					ModUnix: f.ModTime.Unix(),
					Total:   total,
				}
				summaryDirty = true
			}
		}
		if state, serr := a.store.LoadDeckState(f.Key, f.Name, now); serr == nil {
			row.counts = estimateDeckCounts(total, state, now)
			row.hasCnt = true
		}
		rows = append(rows, row)
	}
	if summaryDirty {
		_ = a.store.SaveSummaries(a.summaries)
	}
	a.decks = rows
	if a.deckPick >= len(a.decks) {
		a.deckPick = maxInt(0, len(a.decks)-1)
	}
	a.adjustDeckScroll()
	return nil
}

// estimateDeckCounts computes deck-list queue counts without reparsing card bodies.
func estimateDeckCounts(total int, state *DeckState, now time.Time) QueueCounts {
	state.ensureToday(now)
	endToday := endOfLocalDay(now).Unix()
	counts := QueueCounts{Total: total}
	known := 0
	revAvail := 0
	for _, p := range state.Cards {
		known++
		switch p.State {
		case StateLearning, StateRelearning:
			counts.Learning++
		case StateReview:
			if p.IntervalDays >= 21 {
				counts.Mastered++
			}
			if p.DueUnix <= endToday {
				revAvail++
			}
		}
	}
	newAvail := total - known
	if newAvail < 0 {
		newAvail = 0
	}
	if state.Settings.NewLimit < 0 {
		counts.New = newAvail
	} else {
		remNew := state.Settings.NewLimit - state.NewStudiedToday
		if remNew < 0 {
			remNew = 0
		}
		counts.New = minInt(newAvail, remNew)
	}
	if state.Settings.ReviewLimit < 0 {
		counts.Review = revAvail
	} else {
		remRev := state.Settings.ReviewLimit - state.ReviewStudiedToday
		if remRev < 0 {
			remRev = 0
		}
		counts.Review = minInt(revAvail, remRev)
	}
	return counts
}

func (a *ankiApp) openSelectedDeck() {
	if len(a.decks) == 0 || a.deckPick < 0 || a.deckPick >= len(a.decks) {
		return
	}
	file := a.decks[a.deckPick].file
	parsed, err := loadDeckFile(file.Path)
	if err != nil {
		a.message = "打开失败: " + err.Error()
		return
	}
	if len(parsed.Cards) == 0 {
		a.message = "词库为空，未解析到卡片"
		return
	}
	now := a.now()
	state, err := a.store.LoadDeckState(file.Key, file.Name, now)
	if err != nil {
		a.message = "读取进度失败，已重置: " + err.Error()
		state = newDeckState(file.Name, now)
	}
	if parsed.MaxCols > 1 && state.Settings.FrontColCount >= parsed.MaxCols {
		state.Settings.FrontColCount = parsed.MaxCols - 1
	}
	a.activeFile = file
	a.activeDeck = parsed
	a.activeState = state
	a.summaries[file.Key] = DeckSummary{
		Key:     file.Key,
		Size:    file.Size,
		ModUnix: file.ModTime.Unix(),
		Total:   len(parsed.Cards),
	}
	_ = a.store.SaveSummaries(a.summaries)
	a.undo = undoSnapshot{}
	a.message = ""
	a.view = viewStudy
	a.forceFull = true
	a.pickNextCard()
}

func (a *ankiApp) pickNextCard() {
	if a.activeDeck == nil || a.activeState == nil {
		a.currentCardIdx = -1
		return
	}
	idx, waitDue := a.activeState.NextCard(a.activeDeck.Cards, a.now())
	a.currentCardIdx = idx
	a.nextWaitDue = waitDue
	a.revealed = false
	a.selectedRating = 2
	a.scrollLine = 0
	a.refreshActiveDeckRow()
}

func (a *ankiApp) refreshActiveDeckRow() {
	if a.activeDeck == nil || a.activeState == nil {
		return
	}
	counts := a.activeState.Counts(a.activeDeck.Cards, a.now())
	for i := range a.decks {
		if a.decks[i].file.Key == a.activeFile.Key {
			a.decks[i].counts = counts
			a.decks[i].hasCnt = true
			break
		}
	}
}

func (a *ankiApp) saveProgress() error {
	if !a.dirty || a.activeState == nil || a.activeFile.Key == "" {
		return nil
	}
	if err := a.store.SaveDeckState(a.activeFile.Key, a.activeState); err != nil {
		return err
	}
	a.dirty = false
	return nil
}

// handleEvent processes one device key event. Returns true to exit the application.
func (a *ankiApp) handleEvent(event c1device.Event) bool {
	a.message = ""
	switch a.view {
	case viewDeckList:
		return a.handleDeckListEvent(event)
	case viewStudy:
		return a.handleStudyEvent(event)
	case viewSettings:
		return a.handleSettingsEvent(event)
	}
	return false
}

func (a *ankiApp) handleDeckListEvent(event c1device.Event) bool {
	switch event.Key {
	case c1device.KeyBack, c1device.KeyLeft:
		return true
	case c1device.KeyUp, c1device.KeyVolumeDown:
		if len(a.decks) > 0 {
			step := 1
			if event.Repeat {
				step = 5
			}
			a.deckPick = maxInt(0, a.deckPick-step)
			a.adjustDeckScroll()
		}
	case c1device.KeyDown, c1device.KeyVolumeUp:
		if len(a.decks) > 0 {
			step := 1
			if event.Repeat {
				step = 5
			}
			a.deckPick = minInt(len(a.decks)-1, a.deckPick+step)
			a.adjustDeckScroll()
		}
	case c1device.KeyOK, c1device.KeyRight:
		if len(a.decks) == 0 {
			if err := a.rescanDecks(); err != nil {
				a.message = "扫描失败: " + err.Error()
			}
			return false
		}
		a.openSelectedDeck()
	case c1device.KeyRune:
		if event.Rune == 'r' || event.Rune == 'R' {
			if err := a.rescanDecks(); err != nil {
				a.message = "扫描失败: " + err.Error()
			} else {
				a.forceFull = true
			}
		}
	}
	return false
}

func (a *ankiApp) handleStudyEvent(event c1device.Event) bool {
	// Return to deck list on Back (and Left when front is shown or queue done).
	if event.Key == c1device.KeyBack {
		a.leaveStudyToDeckList()
		return false
	}

	if event.Key == c1device.KeyRune {
		switch event.Rune {
		case 'o', 'O':
			a.settingPick = 0
			a.confirmReset = false
			a.view = viewSettings
			a.forceFull = true
			return false
		case 'z', 'Z', '\b':
			a.performUndo()
			return false
		}
	}

	// Done screen
	if a.currentCardIdx < 0 || a.activeDeck == nil || a.currentCardIdx >= len(a.activeDeck.Cards) {
		if event.Key == c1device.KeyLeft {
			a.leaveStudyToDeckList()
		}
		return false
	}

	if !a.revealed {
		switch event.Key {
		case c1device.KeyLeft:
			a.leaveStudyToDeckList()
		case c1device.KeyOK, c1device.KeyRight:
			a.revealed = true
			a.selectedRating = 2
			a.scrollLine = 0
		case c1device.KeyUp, c1device.KeyVolumeDown:
			a.scrollBody(-1, event.Repeat)
		case c1device.KeyDown, c1device.KeyVolumeUp:
			a.scrollBody(1, event.Repeat)
		}
		return false
	}

	// Answer revealed: handle scrolling, 1-4 / Q-R quick rating, or Left/Right + OK.
	switch event.Key {
	case c1device.KeyUp, c1device.KeyVolumeDown:
		a.scrollBody(-1, event.Repeat)
	case c1device.KeyDown, c1device.KeyVolumeUp:
		a.scrollBody(1, event.Repeat)
	case c1device.KeyLeft:
		if a.selectedRating > 0 {
			a.selectedRating--
		}
	case c1device.KeyRight:
		if a.selectedRating < 3 {
			a.selectedRating++
		}
	case c1device.KeyOK:
		a.submitRating(Rating(a.selectedRating + 1))
	case c1device.KeyRune:
		switch event.Rune {
		case '1', 'q', 'Q':
			a.submitRating(RatingAgain)
		case '2', 'w', 'W':
			a.submitRating(RatingHard)
		case '3', 'e', 'E':
			a.submitRating(RatingGood)
		case '4', 'r', 'R':
			a.submitRating(RatingEasy)
		}
	}
	return false
}

func (a *ankiApp) leaveStudyToDeckList() {
	if err := a.saveProgress(); err != nil {
		a.message = "保存失败: " + err.Error()
	}
	a.refreshActiveDeckRow()
	a.view = viewDeckList
	a.forceFull = true
}

func (a *ankiApp) submitRating(rating Rating) {
	if a.activeDeck == nil || a.activeState == nil || a.currentCardIdx < 0 || a.currentCardIdx >= len(a.activeDeck.Cards) {
		return
	}
	now := a.now()
	a.activeState.ensureToday(now)
	card := a.activeDeck.Cards[a.currentCardIdx]
	prev, hadPrev := a.activeState.Cards[card.ID]
	a.undo = undoSnapshot{
		valid:              true,
		cardIndex:          a.currentCardIdx,
		cardID:             card.ID,
		hadPrev:            hadPrev,
		prevProgress:       prev,
		newStudiedToday:    a.activeState.NewStudiedToday,
		reviewStudiedToday: a.activeState.ReviewStudiedToday,
	}
	a.activeState.ApplyRating(card.ID, rating, now)
	a.dirty = true
	a.pickNextCard()
}

func (a *ankiApp) performUndo() {
	if !a.undo.valid || a.activeState == nil || a.activeDeck == nil {
		return
	}
	if a.undo.hadPrev {
		a.activeState.Cards[a.undo.cardID] = a.undo.prevProgress
	} else {
		delete(a.activeState.Cards, a.undo.cardID)
	}
	a.activeState.NewStudiedToday = a.undo.newStudiedToday
	a.activeState.ReviewStudiedToday = a.undo.reviewStudiedToday
	a.currentCardIdx = a.undo.cardIndex
	a.revealed = false
	a.selectedRating = 2
	a.scrollLine = 0
	a.undo = undoSnapshot{}
	a.dirty = true
	a.refreshActiveDeckRow()
}

func (a *ankiApp) handleSettingsEvent(event c1device.Event) bool {
	const settingCount = 5
	switch event.Key {
	case c1device.KeyBack:
		a.confirmReset = false
		a.view = viewStudy
		a.forceFull = true
		a.pickNextCard()
	case c1device.KeyUp, c1device.KeyVolumeDown:
		a.confirmReset = false
		if a.settingPick > 0 {
			a.settingPick--
		}
	case c1device.KeyDown, c1device.KeyVolumeUp:
		a.confirmReset = false
		if a.settingPick < settingCount-1 {
			a.settingPick++
		}
	case c1device.KeyLeft:
		if a.settingPick == 4 {
			if a.confirmReset {
				a.confirmReset = false
				return false
			}
			a.view = viewStudy
			a.forceFull = true
			a.pickNextCard()
			return false
		}
		a.adjustSetting(-1)
	case c1device.KeyRight, c1device.KeyOK:
		a.adjustSetting(1)
	}
	return false
}

func (a *ankiApp) adjustSetting(delta int) {
	if a.activeState == nil || a.activeDeck == nil {
		return
	}
	switch a.settingPick {
	case 0: // Daily new limit
		a.activeState.Settings.NewLimit = cyclePreset(newLimitPresets, a.activeState.Settings.NewLimit, delta)
		a.dirty = true
	case 1: // Daily review limit
		a.activeState.Settings.ReviewLimit = cyclePreset(reviewLimitPresets, a.activeState.Settings.ReviewLimit, delta)
		a.dirty = true
	case 2: // Front column count
		maxFront := maxInt(1, a.activeDeck.MaxCols-1)
		cur := a.activeState.Settings.FrontColCount
		cur += delta
		if cur < 1 {
			cur = maxFront
		} else if cur > maxFront {
			cur = 1
		}
		a.activeState.Settings.FrontColCount = cur
		a.dirty = true
	case 3: // Swap front/back
		a.activeState.Settings.SwapFrontBack = !a.activeState.Settings.SwapFrontBack
		a.dirty = true
	case 4: // Reset deck progress (two-step confirm)
		if !a.confirmReset {
			a.confirmReset = true
			return
		}
		settings := a.activeState.Settings
		a.activeState = newDeckState(a.activeFile.Name, a.now())
		a.activeState.Settings = settings
		a.undo = undoSnapshot{}
		a.confirmReset = false
		a.dirty = true
		_ = a.saveProgress()
		a.view = viewStudy
		a.forceFull = true
		a.pickNextCard()
	}
}

func cyclePreset(presets []int, current, delta int) int {
	idx := 0
	found := false
	for i, v := range presets {
		if v == current {
			idx = i
			found = true
			break
		}
	}
	if !found {
		return presets[0]
	}
	idx = (idx + delta + len(presets)) % len(presets)
	return presets[idx]
}

func (a *ankiApp) scrollBody(delta int, repeat bool) {
	lines := a.currentBodyLines()
	maxScroll := maxInt(0, len(lines)-bodyVisible)
	step := delta
	if repeat {
		step *= 3
	}
	a.scrollLine = clampInt(a.scrollLine+step, 0, maxScroll)
}

func (a *ankiApp) adjustDeckScroll() {
	if a.deckPick < a.deckTop {
		a.deckTop = a.deckPick
	}
	if a.deckPick >= a.deckTop+listVisible {
		a.deckTop = a.deckPick - listVisible + 1
	}
	maxTop := maxInt(0, len(a.decks)-listVisible)
	a.deckTop = clampInt(a.deckTop, 0, maxTop)
}

type bodyLine struct {
	text      string
	separator bool
}

func (a *ankiApp) cardSides(card Card) (frontText, backText string) {
	frontCols := 1
	swap := false
	if a.activeState != nil {
		if a.activeState.Settings.FrontColCount > 0 {
			frontCols = a.activeState.Settings.FrontColCount
		}
		swap = a.activeState.Settings.SwapFrontBack
	}
	if len(card.Fields) <= 1 {
		front := ""
		if len(card.Fields) == 1 {
			front = card.Fields[0]
		}
		return front, "（此卡片仅有 1 列内容）"
	}
	if frontCols >= len(card.Fields) {
		frontCols = len(card.Fields) - 1
	}
	var frontParts, backParts []string
	for i, f := range card.Fields {
		if strings.TrimSpace(f) == "" {
			continue
		}
		if i < frontCols {
			frontParts = append(frontParts, f)
		} else {
			backParts = append(backParts, f)
		}
	}
	frontText = strings.Join(frontParts, "\n")
	backText = strings.Join(backParts, "\n")
	if backText == "" {
		backText = "（无背面内容）"
	}
	if swap {
		frontText, backText = backText, frontText
	}
	return frontText, backText
}

func (a *ankiApp) currentBodyLines() []bodyLine {
	if a.activeDeck == nil || a.currentCardIdx < 0 || a.currentCardIdx >= len(a.activeDeck.Cards) {
		return nil
	}
	card := a.activeDeck.Cards[a.currentCardIdx]
	front, back := a.cardSides(card)
	wrapWidth := 280
	if !a.revealed {
		return wrapParagraphs(a.bodyFace, front, wrapWidth)
	}
	var lines []bodyLine
	frontFirst := firstNonEmptyLine(front)
	if frontFirst != "" {
		lines = append(lines, bodyLine{text: truncateText(a.bodyFace, frontFirst, wrapWidth)})
		lines = append(lines, bodyLine{separator: true})
	}
	lines = append(lines, wrapParagraphs(a.bodyFace, back, wrapWidth)...)
	if strings.TrimSpace(card.Tags) != "" {
		lines = append(lines, bodyLine{text: truncateText(a.uiFace, "标签: "+card.Tags, wrapWidth)})
	}
	return lines
}

func wrapParagraphs(face *c1device.Face, text string, width int) []bodyLine {
	if strings.TrimSpace(text) == "" {
		return []bodyLine{{text: ""}}
	}
	paragraphs := strings.Split(text, "\n")
	var out []bodyLine
	for _, p := range paragraphs {
		if strings.TrimSpace(p) == "" {
			if len(out) > 0 && out[len(out)-1].text != "" {
				out = append(out, bodyLine{text: ""})
			}
			continue
		}
		wrapped := face.Wrap(p, width)
		for _, w := range wrapped {
			out = append(out, bodyLine{text: w})
		}
	}
	if len(out) == 0 {
		out = append(out, bodyLine{text: ""})
	}
	return out
}

func firstNonEmptyLine(text string) string {
	for _, line := range strings.Split(text, "\n") {
		if s := strings.TrimSpace(line); s != "" {
			return s
		}
	}
	return ""
}

func (a *ankiApp) render() c1device.Frame {
	canvas := c1device.NewCanvas()
	switch a.view {
	case viewDeckList:
		a.renderDeckList(canvas)
	case viewStudy:
		a.renderStudy(canvas)
	case viewSettings:
		a.renderSettings(canvas)
	}
	return canvas.Frame(128)
}

func (a *ankiApp) renderHeader(canvas *c1device.Canvas, left, right string) {
	rightWidth := 0
	if right != "" {
		rightWidth = a.uiFace.Measure(right)
		canvas.DrawTextRight(a.uiFace, c1device.DisplayWidth-4, 1, right)
	}
	maxLeft := c1device.DisplayWidth - 8 - rightWidth
	if rightWidth > 0 {
		maxLeft -= 6
	}
	canvas.DrawText(a.uiFace, 4, 1, truncateText(a.uiFace, left, maxInt(16, maxLeft)))
	canvas.DrawLine(0, headerBottomY, c1device.DisplayWidth-1, headerBottomY)
}

func (a *ankiApp) renderFooter(canvas *c1device.Canvas, hint string) {
	canvas.DrawLine(0, footerLineY, c1device.DisplayWidth-1, footerLineY)
	if a.message != "" {
		canvas.DrawText(a.uiFace, 4, footerTextY, truncateText(a.uiFace, a.message, c1device.DisplayWidth-8))
		return
	}
	canvas.DrawTextCentered(a.uiFace, c1device.DisplayWidth/2, footerTextY, hint)
}

func (a *ankiApp) renderDeckList(canvas *c1device.Canvas) {
	right := fmt.Sprintf("%d 个牌组", len(a.decks))
	a.renderHeader(canvas, "Anki 词库", right)

	if len(a.decks) == 0 {
		lines := []string{
			"未找到词库文件",
			"将Anki导出的.txt/.tsv放入",
			"/storage/mtp/Anki",
			"按 OK 重新扫描",
		}
		top := bodyTopY + (bodyBottomY-bodyTopY-len(lines)*20)/2
		for i, line := range lines {
			canvas.DrawTextCentered(a.uiFace, c1device.DisplayWidth/2, top+i*20, line)
		}
		a.renderFooter(canvas, "←退出  OK扫描  R刷新")
		return
	}

	hasScroll := len(a.decks) > listVisible
	rowRight := c1device.DisplayWidth - 4
	if hasScroll {
		rowRight = c1device.DisplayWidth - 10
	}

	end := minInt(len(a.decks), a.deckTop+listVisible)
	for i := a.deckTop; i < end; i++ {
		row := a.decks[i]
		y := bodyTopY + (i-a.deckTop)*listRowHeight
		countStr := ""
		if row.hasCnt {
			countStr = fmt.Sprintf("新%d 学%d 复%d", row.counts.New, row.counts.Learning, row.counts.Review)
		}
		countW := a.uiFace.Measure(countStr)
		nameMaxW := rowRight - 6 - countW - 6
		canvas.DrawText(a.uiFace, 6, y+3, truncateText(a.uiFace, row.file.Name, maxInt(32, nameMaxW)))
		if countStr != "" {
			canvas.DrawTextRight(a.uiFace, rowRight-2, y+3, countStr)
		}
		if i == a.deckPick {
			canvas.InvertRect(image.Rect(2, y, rowRight, y+listRowHeight-1))
		}
	}
	if hasScroll {
		a.renderScrollBar(canvas, a.deckPick, len(a.decks))
	}
	a.renderFooter(canvas, "←退出  ↑↓选择  OK学习  R刷新")
}

func (a *ankiApp) renderStudy(canvas *c1device.Canvas) {
	if a.activeDeck == nil || a.activeState == nil {
		a.renderHeader(canvas, "Anki", "")
		a.renderFooter(canvas, "←牌组")
		return
	}
	now := a.now()
	counts := a.activeState.Counts(a.activeDeck.Cards, now)
	right := fmt.Sprintf("新%d 学%d 复%d", counts.New, counts.Learning, counts.Review)
	a.renderHeader(canvas, a.activeDeck.Name, right)

	// Done screen
	if a.currentCardIdx < 0 || a.currentCardIdx >= len(a.activeDeck.Cards) {
		lines := []string{
			"今日学习已完成！",
			fmt.Sprintf("今日新学 %d  复习 %d", a.activeState.NewStudiedToday, a.activeState.ReviewStudiedToday),
			fmt.Sprintf("总词数 %d  已掌握 %d", counts.Total, counts.Mastered),
		}
		if !a.nextWaitDue.IsZero() && a.nextWaitDue.After(now) {
			mins := int(a.nextWaitDue.Sub(now).Minutes()) + 1
			lines = append(lines, fmt.Sprintf("下次待学: 约%d分钟后", mins))
		}
		top := bodyTopY + (bodyBottomY-bodyTopY-len(lines)*20)/2
		for i, line := range lines {
			canvas.DrawTextCentered(a.uiFace, c1device.DisplayWidth/2, top+i*20, line)
		}
		if a.undo.valid {
			a.renderFooter(canvas, "←牌组  Z撤销  O设置")
		} else {
			a.renderFooter(canvas, "←牌组  O牌组设置")
		}
		return
	}

	lines := a.currentBodyLines()
	maxScroll := maxInt(0, len(lines)-bodyVisible)
	a.scrollLine = clampInt(a.scrollLine, 0, maxScroll)
	needScroll := len(lines) > bodyVisible

	if !a.revealed && !needScroll && len(lines) <= 3 {
		// Clean centered presentation for short vocabulary front cards.
		totalH := len(lines) * bodyLineStep
		top := bodyTopY + (bodyBottomY-bodyTopY-totalH)/2
		for i, bl := range lines {
			y := top + i*bodyLineStep
			if len(lines) == 1 && a.bodyFace.Measure(bl.text) <= 264 {
				canvas.DrawTextCentered(a.bodyFace, c1device.DisplayWidth/2, y, bl.text)
			} else {
				canvas.DrawText(a.bodyFace, 6, y, bl.text)
			}
		}
	} else {
		end := minInt(len(lines), a.scrollLine+bodyVisible)
		for i := a.scrollLine; i < end; i++ {
			bl := lines[i]
			y := bodyTopY + (i-a.scrollLine)*bodyLineStep
			if bl.separator {
				midY := y + 8
				for x := 6; x < 284; x += 4 {
					canvas.DrawLine(x, midY, minInt(x+1, 283), midY)
				}
				continue
			}
			canvas.DrawText(a.bodyFace, 6, y, bl.text)
		}
		if needScroll {
			a.renderScrollBar(canvas, a.scrollLine, maxScroll+1)
		}
	}

	if !a.revealed {
		if a.undo.valid {
			a.renderFooter(canvas, "←牌组  OK翻面  Z撤销  O设置")
		} else {
			a.renderFooter(canvas, "←牌组  OK显示答案  O设置")
		}
		return
	}

	// Render 4-cell Anki rating bar in the footer area.
	a.renderRatingBar(canvas, now)
}

func (a *ankiApp) renderRatingBar(canvas *c1device.Canvas, now time.Time) {
	canvas.DrawLine(0, footerLineY, c1device.DisplayWidth-1, footerLineY)
	card := a.activeDeck.Cards[a.currentCardIdx]
	prev := a.activeState.cardProgress(card.ID)
	previews := PreviewIntervals(prev, now)
	names := [4]string{"1重", "2难", "3良", "4简"}

	cellW := c1device.DisplayWidth / 4 // 74px each
	for i := 0; i < 4; i++ {
		x0 := i * cellW
		x1 := x0 + cellW
		if i == 3 {
			x1 = c1device.DisplayWidth
		}
		if i > 0 {
			canvas.DrawLine(x0, footerLineY+1, x0, c1device.DisplayHeight-1)
		}
		label := names[i] + " " + previews[i]
		if a.uiFace.Measure(label) > (x1 - x0 - 4) {
			label = names[i] + previews[i]
		}
		label = truncateText(a.uiFace, label, x1-x0-2)
		canvas.DrawTextCentered(a.uiFace, (x0+x1)/2, footerTextY, label)
		if i == a.selectedRating {
			canvas.InvertRect(image.Rect(x0+1, footerLineY+1, x1-1, c1device.DisplayHeight))
		}
	}
}

func (a *ankiApp) renderSettings(canvas *c1device.Canvas) {
	deckName := ""
	if a.activeDeck != nil {
		deckName = a.activeDeck.Name
	}
	a.renderHeader(canvas, "牌组设置", deckName)
	if a.activeState == nil || a.activeDeck == nil {
		a.renderFooter(canvas, "←返回")
		return
	}

	s := a.activeState.Settings
	resetLabel := "重置本牌组进度"
	resetVal := "按OK执行"
	if a.confirmReset {
		resetLabel = "确认清空全部进度?"
		resetVal = "再按OK"
	}
	swapVal := "关"
	if s.SwapFrontBack {
		swapVal = "开"
	}
	items := [5][2]string{
		{"每日新词上限", formatLimit(s.NewLimit)},
		{"每日复习上限", formatLimit(s.ReviewLimit)},
		{"正面显示列数", fmt.Sprintf("%d 列（共%d列）", s.FrontColCount, maxInt(1, a.activeDeck.MaxCols))},
		{"正反面互换", swapVal},
		{resetLabel, resetVal},
	}

	for i, item := range items {
		y := bodyTopY + i*listRowHeight
		canvas.DrawText(a.uiFace, 6, y+3, item[0])
		canvas.DrawTextRight(a.uiFace, c1device.DisplayWidth-6, y+3, item[1])
		if i == a.settingPick {
			canvas.InvertRect(image.Rect(2, y, c1device.DisplayWidth-2, y+listRowHeight-1))
		}
	}
	a.renderFooter(canvas, "←返回  ↑↓选择  OK/→修改")
}

func (a *ankiApp) renderScrollBar(canvas *c1device.Canvas, index, count int) {
	canvas.DrawScrollIndicator(c1device.DisplayWidth-4, bodyTopY, bodyBottomY, index, count)
}

func formatLimit(v int) string {
	if v < 0 {
		return "不限"
	}
	return fmt.Sprintf("%d 张", v)
}

func truncateText(face *c1device.Face, text string, maxWidth int) string {
	if maxWidth <= 0 || text == "" {
		return ""
	}
	if face.Measure(text) <= maxWidth {
		return text
	}
	ellipsis := "…"
	ellipsisW := face.Measure(ellipsis)
	if ellipsisW >= maxWidth {
		return ""
	}
	runes := []rune(text)
	width := 0
	end := 0
	for i, r := range runes {
		w := face.Measure(string(r))
		if width+w+ellipsisW > maxWidth {
			break
		}
		width += w
		end = i + 1
	}
	return string(runes[:end]) + ellipsis
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func clampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}
