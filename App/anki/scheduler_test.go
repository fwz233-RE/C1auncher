package main

import (
	"testing"
	"time"
)

func TestScheduleNewLearningReviewLapse(t *testing.T) {
	base := time.Date(2026, 12, 2, 10, 0, 0, 0, time.Local)
	p := CardProgress{State: StateNew, Ease: defaultEaseFactor}

	// New -> Good enters learning step 1 (10m).
	p = ScheduleCard(p, RatingGood, base)
	if p.State != StateLearning || p.Step != 1 {
		t.Fatalf("expected learning step 1, got %+v", p)
	}
	if got := time.Unix(p.DueUnix, 0).Sub(base); got != 10*time.Minute {
		t.Fatalf("expected 10m due, got %v", got)
	}

	// Learning step 1 -> Good graduates to 1 day Review.
	p = ScheduleCard(p, RatingGood, base.Add(10*time.Minute))
	if p.State != StateReview || p.IntervalDays != 1 || p.Reps != 1 {
		t.Fatalf("expected graduated 1d review, got %+v", p)
	}

	// Review (1d, ease 2.5) -> Good grows to 3 days.
	day2 := base.AddDate(0, 0, 1)
	p = ScheduleCard(p, RatingGood, day2)
	if p.State != StateReview || p.IntervalDays != 3 {
		t.Fatalf("expected 3d review interval, got %+v", p)
	}

	// Review (3d) -> Easy increases ease and grows faster.
	day5 := day2.AddDate(0, 0, 3)
	p = ScheduleCard(p, RatingEasy, day5)
	if p.State != StateReview || p.IntervalDays < 9 || p.Ease <= 2.6 {
		t.Fatalf("expected easy boost, got %+v", p)
	}

	// Review -> Again triggers Relearning with lapse count & reduced ease.
	prevIv := p.IntervalDays
	prevEase := p.Ease
	p = ScheduleCard(p, RatingAgain, day5.AddDate(0, 0, prevIv))
	if p.State != StateRelearning || p.Lapses != 1 || p.Ease >= prevEase || p.IntervalDays >= prevIv {
		t.Fatalf("expected relearning lapse penalty, got %+v", p)
	}

	// Relearning -> Good returns to Review.
	p = ScheduleCard(p, RatingGood, day5.AddDate(0, 0, prevIv).Add(10*time.Minute))
	if p.State != StateReview || p.IntervalDays < 1 {
		t.Fatalf("expected re-graduated review, got %+v", p)
	}
}

func TestDeckQueuePriorityAndDailyLimits(t *testing.T) {
	now := time.Date(2026, 12, 2, 9, 0, 0, 0, time.Local)
	cards := []Card{
		{ID: "c1", Fields: []string{"one", "一"}},
		{ID: "c2", Fields: []string{"two", "二"}},
		{ID: "c3", Fields: []string{"three", "三"}},
	}
	state := newDeckState("Test", now)
	state.Settings.NewLimit = 2

	// First card should be c1 (new).
	idx, _ := state.NextCard(cards, now)
	if idx != 0 {
		t.Fatalf("expected c1 first, got %d", idx)
	}
	// Rate c1 Good -> learning due in 10m.
	state.ApplyRating("c1", RatingGood, now)
	// Next should be c2 (new, since c1 is not immediately due yet).
	idx, _ = state.NextCard(cards, now)
	if idx != 1 {
		t.Fatalf("expected c2 next, got %d", idx)
	}
	// Rate c2 Easy -> review in 4 days. Now 2 new cards studied today == NewLimit.
	state.ApplyRating("c2", RatingEasy, now)

	// c3 should NOT be served today due to NewLimit=2, so learn-ahead picks c1!
	idx, _ = state.NextCard(cards, now)
	if idx != 0 {
		t.Fatalf("expected learn-ahead c1, got %d", idx)
	}
	// Graduate c1 -> today's queue is now complete.
	state.ApplyRating("c1", RatingGood, now)
	idx, wait := state.NextCard(cards, now)
	if idx != -1 || !wait.IsZero() {
		t.Fatalf("expected done queue, got idx=%d wait=%v", idx, wait)
	}

	// Next day: c1 is due for review (1d), and daily new limit resets so c3 is available.
	tomorrow := now.AddDate(0, 0, 1)
	counts := state.Counts(cards, tomorrow)
	if counts.Review != 1 || counts.New != 1 {
		t.Fatalf("expected 1 review + 1 new tomorrow, got %+v", counts)
	}
	// Review takes priority over new.
	idx, _ = state.NextCard(cards, tomorrow)
	if idx != 0 {
		t.Fatalf("expected due review c1 before new c3, got %d", idx)
	}
}

func TestPreviewIntervalsFormat(t *testing.T) {
	now := time.Date(2026, 12, 2, 12, 0, 0, 0, time.Local)
	p := CardProgress{State: StateNew, Ease: defaultEaseFactor}
	got := PreviewIntervals(p, now)
	if got != [4]string{"1分", "6分", "10分", "4天"} {
		t.Fatalf("unexpected new-card interval previews: %#v", got)
	}
}
