package scheduler

import (
	"context"
	"errors"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"mywa/internal/db"
)

type fakeSender struct {
	mu      sync.Mutex
	sent    []string
	failJID string
}

func (f *fakeSender) SendGreeting(_ context.Context, jidStr, _ string, _ []byte, _ string, _ bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if jidStr == f.failJID {
		return errors.New("simulated send failure")
	}
	f.sent = append(f.sent, jidStr)
	return nil
}

func TestRunnerCompleteAndRetryFailed(t *testing.T) {
	store, err := db.Open(filepath.Join(t.TempDir(), "mywa.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()

	sender := &fakeSender{failJID: "222@s.whatsapp.net"}
	runner := NewRunner(sender, store)

	items := []Item{
		{JID: "111@s.whatsapp.net", DisplayName: "Alice", RenderedText: "Hi Alice"},
		{JID: "222@s.whatsapp.net", DisplayName: "Bob", RenderedText: "Hi Bob"},
	}

	_, err = runner.Start(items, nil, "", Config{MinDelaySec: 0, MaxDelaySec: 0, BatchSize: 0})
	if err != nil {
		t.Fatalf("Start failed: %v", err)
	}

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		snap := runner.Snapshot()
		if snap.State == StateCompleted {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}

	snap := runner.Snapshot()
	if snap.State != StateCompleted || snap.Sent != 1 || snap.Failed != 1 {
		t.Fatalf("unexpected snapshot after run: %+v", snap)
	}

	// Fix failure and retry failed item.
	sender.mu.Lock()
	sender.failJID = ""
	sender.mu.Unlock()

	_, err = runner.RetryFailed()
	if err != nil {
		t.Fatalf("RetryFailed failed: %v", err)
	}

	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		snap = runner.Snapshot()
		if snap.State == StateCompleted {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if snap.Sent != 1 || snap.Failed != 0 {
		t.Fatalf("expected retry to succeed, got %+v", snap)
	}
}

func TestRunnerScheduledStartAndStartNow(t *testing.T) {
	store, err := db.Open(filepath.Join(t.TempDir(), "mywa.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()

	sender := &fakeSender{}
	runner := NewRunner(sender, store)

	items := []Item{
		{JID: "111@s.whatsapp.net", DisplayName: "Alice", RenderedText: "Hi Alice"},
		{JID: "222@s.whatsapp.net", DisplayName: "Bob", RenderedText: "Hi Bob"},
	}

	future := time.Now().Add(1 * time.Hour).UTC().Format(time.RFC3339)
	snap, err := runner.Start(items, nil, "", Config{
		MinDelaySec: 0,
		MaxDelaySec: 0,
		BatchSize:   0,
		StartAtISO:  future,
	})
	if err != nil {
		t.Fatalf("scheduled Start failed: %v", err)
	}
	if snap.State != StateScheduled || snap.ScheduledStartISO == "" || snap.NextSendInSec <= 0 {
		t.Fatalf("expected scheduled snapshot, got %+v", snap)
	}

	// Start immediately via Resume().
	if err := runner.Resume(); err != nil {
		t.Fatalf("Resume() on scheduled campaign failed: %v", err)
	}

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		snap = runner.Snapshot()
		if snap.State == StateCompleted {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}

	if snap.State != StateCompleted || snap.Sent != 2 {
		t.Fatalf("expected completed with 2 sent, got %+v", snap)
	}
	if snap.LastSentName != "Bob" || snap.LastSentAt == "" || snap.LastSentStatus != ItemSent {
		t.Fatalf("unexpected LastSent metadata: %+v", snap)
	}
	if snap.Items[0].ProcessedSeq <= 0 || snap.Items[1].ProcessedSeq <= snap.Items[0].ProcessedSeq {
		t.Fatalf("expected strictly increasing ProcessedSeq, got item0=%d item1=%d",
			snap.Items[0].ProcessedSeq, snap.Items[1].ProcessedSeq)
	}
}

func TestRunnerScheduledAbort(t *testing.T) {
	store, err := db.Open(filepath.Join(t.TempDir(), "mywa.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()

	sender := &fakeSender{}
	runner := NewRunner(sender, store)

	items := []Item{{JID: "111@s.whatsapp.net", DisplayName: "Alice", RenderedText: "Hi Alice"}}
	future := time.Now().Add(1 * time.Hour).UTC().Format(time.RFC3339)
	if _, err := runner.Start(items, nil, "", Config{StartAtISO: future}); err != nil {
		t.Fatalf("scheduled Start failed: %v", err)
	}
	if err := runner.Abort(); err != nil {
		t.Fatalf("Abort on scheduled campaign failed: %v", err)
	}

	deadline := time.Now().Add(2 * time.Second)
	var snap Snapshot
	for time.Now().Before(deadline) {
		snap = runner.Snapshot()
		if snap.State == StateAborted {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if snap.State != StateAborted || snap.Sent != 0 {
		t.Fatalf("expected aborted with 0 sent, got %+v", snap)
	}
}
