package main

import (
	"fmt"
	"math"
	"time"
)

type CardState uint8

const (
	StateNew CardState = iota
	StateLearning
	StateReview
	StateRelearning
)

type Rating uint8

const (
	RatingAgain Rating = 1
	RatingHard  Rating = 2
	RatingGood  Rating = 3
	RatingEasy  Rating = 4
)

const (
	defaultEaseFactor    = 2.50
	minEaseFactor        = 1.30
	defaultNewLimit      = 20
	defaultReviewLimit   = 200
	learnAheadWindow     = 20 * time.Minute
	graduatingInterval   = 1 // days
	easyNewInterval      = 4 // days
	maxReviewIntervalDay = 36500
)

var learningSteps = []time.Duration{
	1 * time.Minute,
	10 * time.Minute,
}

var relearningSteps = []time.Duration{
	10 * time.Minute,
}

// CardProgress holds SM-2 scheduling state for one card.
type CardProgress struct {
	State        CardState `json:"s"`
	Step         int       `json:"st,omitempty"`
	IntervalDays int       `json:"iv,omitempty"`
	Ease         float64   `json:"ef,omitempty"`
	Reps         int       `json:"r,omitempty"`
	Lapses       int       `json:"l,omitempty"`
	DueUnix      int64     `json:"due,omitempty"`
	LastUnix     int64     `json:"last,omitempty"`
}

// DeckSettings stores user-configurable study options for a deck.
type DeckSettings struct {
	NewLimit      int  `json:"new_limit"`
	ReviewLimit   int  `json:"review_limit"`
	FrontColCount int  `json:"front_cols"`
	SwapFrontBack bool `json:"swap_front_back"`
}

func defaultDeckSettings() DeckSettings {
	return DeckSettings{
		NewLimit:      defaultNewLimit,
		ReviewLimit:   defaultReviewLimit,
		FrontColCount: 1,
		SwapFrontBack: false,
	}
}

// DeckState persists all review progress, daily counters, and settings for a deck.
type DeckState struct {
	Version            int                     `json:"version"`
	DeckName           string                  `json:"deck_name"`
	TodayDate          string                  `json:"today_date"`
	NewStudiedToday    int                     `json:"new_studied_today"`
	ReviewStudiedToday int                     `json:"review_studied_today"`
	Settings           DeckSettings            `json:"settings"`
	Cards              map[string]CardProgress `json:"cards"`
}

func newDeckState(name string, now time.Time) *DeckState {
	return &DeckState{
		Version:   1,
		DeckName:  name,
		TodayDate: localDayKey(now),
		Settings:  defaultDeckSettings(),
		Cards:     make(map[string]CardProgress),
	}
}

func localDayKey(t time.Time) string {
	return t.Local().Format("2006-01-02")
}

func endOfLocalDay(t time.Time) time.Time {
	l := t.Local()
	return time.Date(l.Year(), l.Month(), l.Day(), 23, 59, 59, 0, l.Location())
}

func (s *DeckState) ensureToday(now time.Time) {
	today := localDayKey(now)
	if s.TodayDate != today {
		s.TodayDate = today
		s.NewStudiedToday = 0
		s.ReviewStudiedToday = 0
	}
	if s.Cards == nil {
		s.Cards = make(map[string]CardProgress)
	}
	if s.Settings.NewLimit == 0 {
		s.Settings.NewLimit = defaultNewLimit
	}
	if s.Settings.ReviewLimit == 0 {
		s.Settings.ReviewLimit = defaultReviewLimit
	}
	if s.Settings.FrontColCount <= 0 {
		s.Settings.FrontColCount = 1
	}
}

func (s *DeckState) cardProgress(id string) CardProgress {
	if s == nil || s.Cards == nil {
		return CardProgress{State: StateNew, Ease: defaultEaseFactor}
	}
	p, ok := s.Cards[id]
	if !ok {
		return CardProgress{State: StateNew, Ease: defaultEaseFactor}
	}
	if p.Ease <= 0 {
		p.Ease = defaultEaseFactor
	}
	return p
}

// ScheduleCard computes the next SM-2 scheduling state for a card rating.
func ScheduleCard(prev CardProgress, rating Rating, now time.Time) CardProgress {
	next := prev
	if next.Ease <= 0 {
		next.Ease = defaultEaseFactor
	}
	next.LastUnix = now.Unix()

	switch next.State {
	case StateNew, StateLearning:
		scheduleLearning(&next, rating, now)
	case StateRelearning:
		scheduleRelearning(&next, rating, now)
	case StateReview:
		scheduleReview(&next, rating, now)
	default:
		next.State = StateNew
		scheduleLearning(&next, rating, now)
	}
	return next
}

func scheduleLearning(p *CardProgress, rating Rating, now time.Time) {
	switch rating {
	case RatingAgain:
		p.State = StateLearning
		p.Step = 0
		p.DueUnix = now.Add(learningSteps[0]).Unix()
	case RatingHard:
		p.State = StateLearning
		if p.Step == 0 && len(learningSteps) >= 2 {
			// Anki Hard on first learning step: average of step 0 and step 1 (~6m).
			delay := (learningSteps[0] + learningSteps[1]) / 2
			p.DueUnix = now.Add(delay).Unix()
		} else {
			step := clampStep(p.Step, len(learningSteps))
			p.DueUnix = now.Add(learningSteps[step]).Unix()
		}
	case RatingGood:
		nextStep := p.Step + 1
		if p.State == StateNew {
			nextStep = 1
		}
		if nextStep < len(learningSteps) {
			p.State = StateLearning
			p.Step = nextStep
			p.DueUnix = now.Add(learningSteps[nextStep]).Unix()
		} else {
			p.State = StateReview
			p.Step = 0
			p.IntervalDays = graduatingInterval
			p.Reps++
			p.DueUnix = addDaysStartOfDue(now, p.IntervalDays).Unix()
		}
	case RatingEasy:
		p.State = StateReview
		p.Step = 0
		p.IntervalDays = easyNewInterval
		p.Reps++
		p.DueUnix = addDaysStartOfDue(now, p.IntervalDays).Unix()
	}
}

func scheduleRelearning(p *CardProgress, rating Rating, now time.Time) {
	baseInterval := p.IntervalDays
	if baseInterval < 1 {
		baseInterval = 1
	}
	switch rating {
	case RatingAgain:
		p.State = StateRelearning
		p.Step = 0
		p.DueUnix = now.Add(relearningSteps[0]).Unix()
	case RatingHard:
		p.State = StateRelearning
		step := clampStep(p.Step, len(relearningSteps))
		delay := relearningSteps[step] + relearningSteps[step]/2
		p.DueUnix = now.Add(delay).Unix()
	case RatingGood:
		nextStep := p.Step + 1
		if nextStep < len(relearningSteps) {
			p.State = StateRelearning
			p.Step = nextStep
			p.DueUnix = now.Add(relearningSteps[nextStep]).Unix()
		} else {
			p.State = StateReview
			p.Step = 0
			p.IntervalDays = baseInterval
			p.Reps++
			p.DueUnix = addDaysStartOfDue(now, p.IntervalDays).Unix()
		}
	case RatingEasy:
		p.State = StateReview
		p.Step = 0
		p.IntervalDays = clampInterval(baseInterval + 1)
		p.Reps++
		p.DueUnix = addDaysStartOfDue(now, p.IntervalDays).Unix()
	}
}

func scheduleReview(p *CardProgress, rating Rating, now time.Time) {
	cur := p.IntervalDays
	if cur < 1 {
		cur = 1
	}
	switch rating {
	case RatingAgain:
		p.State = StateRelearning
		p.Step = 0
		p.Lapses++
		p.Ease = math.Max(minEaseFactor, p.Ease-0.20)
		// Preserve half interval (minimum 1 day) for re-graduation.
		p.IntervalDays = clampInterval(int(math.Round(float64(cur) * 0.5)))
		p.DueUnix = now.Add(relearningSteps[0]).Unix()
	case RatingHard:
		p.Ease = math.Max(minEaseFactor, p.Ease-0.15)
		nextIv := int(math.Round(float64(cur) * 1.2))
		if nextIv <= cur {
			nextIv = cur + 1
		}
		p.IntervalDays = clampInterval(nextIv)
		p.Reps++
		p.DueUnix = addDaysStartOfDue(now, p.IntervalDays).Unix()
	case RatingGood:
		nextIv := int(math.Round(float64(cur) * p.Ease))
		if nextIv <= cur {
			nextIv = cur + 1
		}
		p.IntervalDays = clampInterval(nextIv)
		p.Reps++
		p.DueUnix = addDaysStartOfDue(now, p.IntervalDays).Unix()
	case RatingEasy:
		p.Ease = p.Ease + 0.15
		nextIv := int(math.Round(float64(cur) * p.Ease * 1.3))
		if nextIv <= cur+1 {
			nextIv = cur + 2
		}
		p.IntervalDays = clampInterval(nextIv)
		p.Reps++
		p.DueUnix = addDaysStartOfDue(now, p.IntervalDays).Unix()
	}
}

func addDaysStartOfDue(now time.Time, days int) time.Time {
	l := now.Local()
	// Schedule review cards to become available from the start of the target local day.
	return time.Date(l.Year(), l.Month(), l.Day()+days, 0, 0, 0, 0, l.Location())
}

func clampStep(step, length int) int {
	if step < 0 {
		return 0
	}
	if step >= length {
		return length - 1
	}
	return step
}

func clampInterval(days int) int {
	if days < 1 {
		return 1
	}
	if days > maxReviewIntervalDay {
		return maxReviewIntervalDay
	}
	return days
}

// ApplyRating updates the deck state and daily study counters for a rated card.
func (s *DeckState) ApplyRating(cardID string, rating Rating, now time.Time) CardProgress {
	s.ensureToday(now)
	prev := s.cardProgress(cardID)
	next := ScheduleCard(prev, rating, now)
	s.Cards[cardID] = next
	if prev.State == StateNew {
		s.NewStudiedToday++
	} else if prev.State == StateReview {
		s.ReviewStudiedToday++
	}
	return next
}

// QueueCounts summarizes remaining cards in today's study queue.
type QueueCounts struct {
	New      int
	Learning int
	Review   int
	Mastered int
	Total    int
}

func (s *DeckState) Counts(cards []Card, now time.Time) QueueCounts {
	s.ensureToday(now)
	endToday := endOfLocalDay(now).Unix()
	counts := QueueCounts{Total: len(cards)}
	newAvail := 0
	revAvail := 0
	for _, c := range cards {
		p := s.cardProgress(c.ID)
		switch p.State {
		case StateNew:
			newAvail++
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
	if s.Settings.NewLimit < 0 {
		counts.New = newAvail
	} else {
		remNew := s.Settings.NewLimit - s.NewStudiedToday
		if remNew < 0 {
			remNew = 0
		}
		if newAvail < remNew {
			counts.New = newAvail
		} else {
			counts.New = remNew
		}
	}
	if s.Settings.ReviewLimit < 0 {
		counts.Review = revAvail
	} else {
		remRev := s.Settings.ReviewLimit - s.ReviewStudiedToday
		if remRev < 0 {
			remRev = 0
		}
		if revAvail < remRev {
			counts.Review = revAvail
		} else {
			counts.Review = remRev
		}
	}
	return counts
}

// NextCard picks the highest-priority due card in the deck, or -1 if done.
// Also returns the earliest waiting learning due time if no card is ready yet.
func (s *DeckState) NextCard(cards []Card, now time.Time) (int, time.Time) {
	s.ensureToday(now)
	nowUnix := now.Unix()
	endToday := endOfLocalDay(now).Unix()

	// 1. Immediately due learning / relearning card (earliest due first).
	bestLearnIdx := -1
	var bestLearnDue int64
	bestWaitIdx := -1
	var bestWaitDue int64

	// 2. Due review card (earliest due first, respecting daily review limit).
	bestRevIdx := -1
	var bestRevDue int64
	revAllowed := s.Settings.ReviewLimit < 0 || s.ReviewStudiedToday < s.Settings.ReviewLimit

	// 3. First new card in deck order (respecting daily new limit).
	firstNewIdx := -1
	newAllowed := s.Settings.NewLimit < 0 || s.NewStudiedToday < s.Settings.NewLimit

	for i, c := range cards {
		p := s.cardProgress(c.ID)
		switch p.State {
		case StateLearning, StateRelearning:
			if p.DueUnix <= nowUnix {
				if bestLearnIdx < 0 || p.DueUnix < bestLearnDue {
					bestLearnIdx = i
					bestLearnDue = p.DueUnix
				}
			} else {
				if bestWaitIdx < 0 || p.DueUnix < bestWaitDue {
					bestWaitIdx = i
					bestWaitDue = p.DueUnix
				}
			}
		case StateReview:
			if revAllowed && p.DueUnix <= endToday {
				if bestRevIdx < 0 || p.DueUnix < bestRevDue {
					bestRevIdx = i
					bestRevDue = p.DueUnix
				}
			}
		case StateNew:
			if newAllowed && firstNewIdx < 0 {
				firstNewIdx = i
			}
		}
	}

	if bestLearnIdx >= 0 {
		return bestLearnIdx, time.Time{}
	}
	if bestRevIdx >= 0 {
		return bestRevIdx, time.Time{}
	}
	if firstNewIdx >= 0 {
		return firstNewIdx, time.Time{}
	}
	// 4. Learn-ahead window (like Anki's default 20 min learn-ahead limit).
	if bestWaitIdx >= 0 {
		waitTime := time.Unix(bestWaitDue, 0)
		if waitTime.Sub(now) <= learnAheadWindow {
			return bestWaitIdx, time.Time{}
		}
		return -1, waitTime
	}
	return -1, time.Time{}
}

// PreviewIntervals returns short Chinese interval labels for ratings 1..4.
func PreviewIntervals(prev CardProgress, now time.Time) [4]string {
	ratings := [4]Rating{RatingAgain, RatingHard, RatingGood, RatingEasy}
	var out [4]string
	for i, r := range ratings {
		next := ScheduleCard(prev, r, now)
		if next.State == StateLearning || next.State == StateRelearning {
			mins := int(math.Round(time.Unix(next.DueUnix, 0).Sub(now).Minutes()))
			if mins < 1 {
				mins = 1
			}
			out[i] = fmt.Sprintf("%d分", mins)
		} else {
			out[i] = formatIntervalDays(next.IntervalDays)
		}
	}
	return out
}

func formatIntervalDays(days int) string {
	if days < 1 {
		days = 1
	}
	if days < 30 {
		return fmt.Sprintf("%d天", days)
	}
	if days < 365 {
		months := float64(days) / 30.0
		if months >= 10 {
			return fmt.Sprintf("%d月", int(math.Round(months)))
		}
		return fmt.Sprintf("%.1f月", months)
	}
	years := float64(days) / 365.0
	if years >= 10 {
		return fmt.Sprintf("%d年", int(math.Round(years)))
	}
	return fmt.Sprintf("%.1f年", years)
}
