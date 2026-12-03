package scheduler

import (
	"context"
	"errors"
	"fmt"
	"math"
	"math/rand/v2"
	"strings"
	"sync"
	"time"

	"mywa/internal/db"
	"mywa/internal/wa"
)

// Status constants for campaign and item states.
const (
	StateIdle      = "idle"
	StateScheduled = "scheduled"
	StateRunning   = "running"
	StatePaused    = "paused"
	StateCompleted = "completed"
	StateAborted   = "aborted"

	ItemPending = "pending"
	ItemSending = "sending"
	ItemSent    = "sent"
	ItemFailed  = "failed"
)

// Config controls pacing and anti-lock delays.
type Config struct {
	MinDelaySec      int    `json:"min_delay_sec"`
	MaxDelaySec      int    `json:"max_delay_sec"`
	BatchSize        int    `json:"batch_size"`
	BatchPauseMinSec int    `json:"batch_pause_min_sec"`
	BatchPauseMaxSec int    `json:"batch_pause_max_sec"`
	SimulateTyping   bool   `json:"simulate_typing"`
	Shuffle          bool   `json:"shuffle"`
	StartAtISO       string `json:"start_at_iso,omitempty"`
}

// Item represents a single recipient message in the queue.
type Item struct {
	JID          string `json:"jid"`
	DisplayName  string `json:"display_name"`
	ListID       *int64 `json:"list_id,omitempty"`
	RenderedText string `json:"rendered_text"`
	Status       string `json:"status"`
	ErrorMsg     string `json:"error_msg,omitempty"`
	SentAt       string `json:"sent_at,omitempty"`
	ProcessedSeq int    `json:"processed_seq,omitempty"`
}

// Snapshot represents the live campaign state streamed via SSE.
type Snapshot struct {
	CampaignID        string `json:"campaign_id"`
	State             string `json:"state"`
	Total             int    `json:"total"`
	Sent              int    `json:"sent"`
	Failed            int    `json:"failed"`
	CurrentIndex      int    `json:"current_index"`
	NextSendInSec     int    `json:"next_send_in_sec"`
	ScheduledStartISO string `json:"scheduled_start_iso,omitempty"`
	LastSentName      string `json:"last_sent_name,omitempty"`
	LastSentJID       string `json:"last_sent_jid,omitempty"`
	LastSentAt        string `json:"last_sent_at,omitempty"`
	LastSentStatus    string `json:"last_sent_status,omitempty"`
	PhaseNote         string `json:"phase_note,omitempty"`
	HasImage          bool   `json:"has_image"`
	Items             []Item `json:"items"`
	LastUpdatedISO    string `json:"last_updated_iso"`
}

// Runner executes greeting campaigns sequentially with human-like pacing.
type Runner struct {
	sender       wa.Sender
	store        *db.Store
	mu           sync.Mutex
	snapshot     Snapshot
	imageData    []byte
	imageMime    string
	cfg          Config
	cancel       context.CancelFunc
	pauseCond    *sync.Cond
	paused       bool
	startNowCh   chan struct{}
	processedSeq int
	listeners    map[chan Snapshot]struct{}
	dateFn       func() time.Time
}

// NewRunner constructs a campaign queue runner.
func NewRunner(sender wa.Sender, store *db.Store) *Runner {
	r := &Runner{
		sender:    sender,
		store:     store,
		snapshot:  Snapshot{State: StateIdle},
		listeners: make(map[chan Snapshot]struct{}),
		dateFn:    time.Now,
	}
	r.pauseCond = sync.NewCond(&r.mu)
	return r
}

// Subscribe listens for live queue snapshots.
func (r *Runner) Subscribe() (<-chan Snapshot, func()) {
	ch := make(chan Snapshot, 16)
	r.mu.Lock()
	r.listeners[ch] = struct{}{}
	cur := r.cloneSnapshotLocked()
	r.mu.Unlock()

	ch <- cur
	return ch, func() {
		r.mu.Lock()
		delete(r.listeners, ch)
		close(ch)
		r.mu.Unlock()
	}
}

// Snapshot returns the current campaign state safely.
func (r *Runner) Snapshot() Snapshot {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.cloneSnapshotLocked()
}

func (r *Runner) cloneSnapshotLocked() Snapshot {
	cp := r.snapshot
	if len(r.snapshot.Items) > 0 {
		cp.Items = make([]Item, len(r.snapshot.Items))
		copy(cp.Items, r.snapshot.Items)
	}
	return cp
}

func (r *Runner) broadcastLocked() {
	r.snapshot.LastUpdatedISO = time.Now().UTC().Format(time.RFC3339)
	snap := r.cloneSnapshotLocked()
	for ch := range r.listeners {
		select {
		case ch <- snap:
		default:
		}
	}
}

func parseScheduleTime(raw string) (time.Time, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return time.Time{}, nil
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t, nil
	}
	if t, err := time.ParseInLocation("2006-01-02T15:04", s, time.Local); err == nil {
		return t, nil
	}
	if t, err := time.ParseInLocation("2006-01-02 15:04", s, time.Local); err == nil {
		return t, nil
	}
	return time.Time{}, fmt.Errorf("invalid start time %q", raw)
}

// Start begins a new campaign (or schedules it if StartAtISO is in the future) if none is actively running, paused, or scheduled.
func (r *Runner) Start(items []Item, imageBytes []byte, imageMime string, cfg Config) (Snapshot, error) {
	if len(items) == 0 {
		return Snapshot{}, errors.New("at least one recipient is required")
	}

	startAt, err := parseScheduleTime(cfg.StartAtISO)
	if err != nil {
		return Snapshot{}, err
	}

	r.mu.Lock()
	if r.snapshot.State == StateRunning || r.snapshot.State == StatePaused || r.snapshot.State == StateScheduled {
		r.mu.Unlock()
		return Snapshot{}, errors.New("a campaign is already active")
	}

	cfg = normalizeConfig(cfg)
	workItems := make([]Item, len(items))
	copy(workItems, items)
	for i := range workItems {
		workItems[i].Status = ItemPending
		workItems[i].ErrorMsg = ""
		workItems[i].SentAt = ""
		workItems[i].ProcessedSeq = 0
	}
	if cfg.Shuffle && len(workItems) > 1 {
		rand.Shuffle(len(workItems), func(i, j int) {
			workItems[i], workItems[j] = workItems[j], workItems[i]
		})
	}

	ctx, cancel := context.WithCancel(context.Background())
	startNowCh := make(chan struct{})
	r.cancel = cancel
	r.paused = false
	r.startNowCh = startNowCh
	r.processedSeq = 0
	r.cfg = cfg
	r.imageData = append([]byte(nil), imageBytes...)
	r.imageMime = imageMime

	now := r.dateFn()
	initState := StateRunning
	scheduledISO := ""
	nextWaitSec := 0
	phaseNote := ""
	if !startAt.IsZero() && startAt.After(now) {
		initState = StateScheduled
		scheduledISO = startAt.Format(time.RFC3339)
		nextWaitSec = max(1, int(math.Ceil(startAt.Sub(now).Seconds())))
		phaseNote = fmt.Sprintf("Scheduled for %s", startAt.Local().Format("Mon 15:04"))
	}

	r.snapshot = Snapshot{
		CampaignID:        fmt.Sprintf("cmp-%d", time.Now().UnixNano()),
		State:             initState,
		Total:             len(workItems),
		CurrentIndex:      -1,
		NextSendInSec:     nextWaitSec,
		ScheduledStartISO: scheduledISO,
		PhaseNote:         phaseNote,
		HasImage:          len(imageBytes) > 0,
		Items:             workItems,
	}
	r.broadcastLocked()
	snap := r.cloneSnapshotLocked()
	r.mu.Unlock()

	go r.runLoop(ctx, startAt, startNowCh)
	return snap, nil
}

// Pause pauses the active campaign before the next send.
func (r *Runner) Pause() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.snapshot.State != StateRunning {
		return errors.New("campaign is not running")
	}
	r.paused = true
	r.snapshot.State = StatePaused
	r.snapshot.PhaseNote = "Paused by user"
	r.broadcastLocked()
	return nil
}

// Resume resumes a paused campaign, or starts a scheduled campaign immediately.
func (r *Runner) Resume() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.snapshot.State == StateScheduled {
		if r.startNowCh != nil {
			close(r.startNowCh)
			r.startNowCh = nil
		}
		r.snapshot.State = StateRunning
		r.snapshot.ScheduledStartISO = ""
		r.snapshot.NextSendInSec = 0
		r.snapshot.PhaseNote = "Starting now..."
		r.broadcastLocked()
		return nil
	}
	if r.snapshot.State != StatePaused {
		return errors.New("campaign is not paused")
	}
	r.paused = false
	r.snapshot.State = StateRunning
	r.snapshot.PhaseNote = "Resumed"
	r.broadcastLocked()
	r.pauseCond.Broadcast()
	return nil
}

// Abort cancels the active or scheduled campaign immediately.
func (r *Runner) Abort() error {
	r.mu.Lock()
	if r.snapshot.State != StateRunning && r.snapshot.State != StatePaused && r.snapshot.State != StateScheduled {
		r.mu.Unlock()
		return errors.New("no active campaign to abort")
	}
	cancel := r.cancel
	r.paused = false
	r.pauseCond.Broadcast()
	r.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	return nil
}

// RetryFailed starts a new run containing only the failed items from the previous campaign.
func (r *Runner) RetryFailed() (Snapshot, error) {
	r.mu.Lock()
	if r.snapshot.State == StateRunning || r.snapshot.State == StatePaused || r.snapshot.State == StateScheduled {
		r.mu.Unlock()
		return Snapshot{}, errors.New("cannot retry while campaign is active")
	}
	var retry []Item
	for _, it := range r.snapshot.Items {
		if it.Status == ItemFailed {
			it.Status = ItemPending
			it.ErrorMsg = ""
			it.SentAt = ""
			it.ProcessedSeq = 0
			retry = append(retry, it)
		}
	}
	img := append([]byte(nil), r.imageData...)
	mime := r.imageMime
	cfg := r.cfg
	cfg.StartAtISO = ""
	r.mu.Unlock()

	if len(retry) == 0 {
		return Snapshot{}, errors.New("no failed messages to retry")
	}
	return r.Start(retry, img, mime, cfg)
}

func (r *Runner) waitUntilStart(ctx context.Context, startAt time.Time, startNowCh <-chan struct{}) bool {
	for {
		now := r.dateFn()
		if !now.Before(startAt) {
			return false
		}
		rem := max(1, int(math.Ceil(startAt.Sub(now).Seconds())))
		r.mu.Lock()
		if ctx.Err() != nil {
			r.mu.Unlock()
			return true
		}
		if r.snapshot.State != StateScheduled {
			r.mu.Unlock()
			return false
		}
		r.snapshot.NextSendInSec = rem
		r.snapshot.PhaseNote = fmt.Sprintf("Scheduled for %s", startAt.Local().Format("Mon 15:04"))
		r.broadcastLocked()
		r.mu.Unlock()

		select {
		case <-ctx.Done():
			return true
		case <-startNowCh:
			return false
		case <-time.After(1 * time.Second):
		}
	}
}

func (r *Runner) runLoop(ctx context.Context, startAt time.Time, startNowCh <-chan struct{}) {
	if !startAt.IsZero() && startAt.After(r.dateFn()) {
		if aborted := r.waitUntilStart(ctx, startAt, startNowCh); aborted {
			r.mu.Lock()
			r.snapshot.State = StateAborted
			r.snapshot.ScheduledStartISO = ""
			r.snapshot.NextSendInSec = 0
			r.snapshot.CurrentIndex = -1
			r.snapshot.PhaseNote = "Aborted by user"
			r.broadcastLocked()
			r.mu.Unlock()
			return
		}
		r.mu.Lock()
		r.snapshot.State = StateRunning
		r.snapshot.ScheduledStartISO = ""
		r.snapshot.NextSendInSec = 0
		r.snapshot.PhaseNote = "Starting scheduled campaign..."
		r.broadcastLocked()
		r.mu.Unlock()
	}

	sentSinceBatch := 0

	for i := 0; ; i++ {
		r.mu.Lock()
		if i >= len(r.snapshot.Items) {
			r.snapshot.State = StateCompleted
			r.snapshot.NextSendInSec = 0
			r.snapshot.CurrentIndex = -1
			r.snapshot.PhaseNote = "All messages processed"
			r.broadcastLocked()
			r.mu.Unlock()
			return
		}

		for r.paused && ctx.Err() == nil {
			r.pauseCond.Wait()
		}
		if ctx.Err() != nil {
			r.snapshot.State = StateAborted
			r.snapshot.NextSendInSec = 0
			r.snapshot.CurrentIndex = -1
			r.snapshot.PhaseNote = "Aborted by user"
			r.broadcastLocked()
			r.mu.Unlock()
			return
		}

		item := r.snapshot.Items[i]
		r.processedSeq++
		r.snapshot.CurrentIndex = i
		r.snapshot.Items[i].Status = ItemSending
		r.snapshot.Items[i].ProcessedSeq = r.processedSeq
		r.snapshot.NextSendInSec = 0
		r.snapshot.PhaseNote = fmt.Sprintf("Sending to %s (%d/%d)...", item.DisplayName, i+1, len(r.snapshot.Items))
		r.broadcastLocked()

		imgBytes := r.imageData
		imgMime := r.imageMime
		cfg := r.cfg
		campaignID := r.snapshot.CampaignID
		r.mu.Unlock()

		sendErr := r.sender.SendGreeting(ctx, item.JID, item.RenderedText, imgBytes, imgMime, cfg.SimulateTyping)

		status := ItemSent
		errMsg := ""
		if sendErr != nil {
			if ctx.Err() != nil {
				r.mu.Lock()
				r.processedSeq++
				r.snapshot.Items[i].Status = ItemFailed
				r.snapshot.Items[i].ErrorMsg = "Aborted"
				r.snapshot.Items[i].ProcessedSeq = r.processedSeq
				r.snapshot.Failed++
				r.snapshot.State = StateAborted
				r.snapshot.NextSendInSec = 0
				r.snapshot.CurrentIndex = -1
				r.snapshot.PhaseNote = "Aborted by user"
				r.broadcastLocked()
				r.mu.Unlock()
				return
			}
			status = ItemFailed
			errMsg = sendErr.Error()
		}

		now := r.dateFn()
		if r.store != nil {
			_ = r.store.AddSendLog(context.Background(), db.SendLog{
				CampaignID:   campaignID,
				DateKey:      now.Format("2006-01-02"),
				ListID:       item.ListID,
				JID:          item.JID,
				DisplayName:  item.DisplayName,
				RenderedText: item.RenderedText,
				HasImage:     len(imgBytes) > 0,
				Status:       status,
				ErrorMsg:     errMsg,
			})
		}

		sentAtStr := now.Format("15:04:05")
		r.mu.Lock()
		r.processedSeq++
		r.snapshot.Items[i].Status = status
		r.snapshot.Items[i].ErrorMsg = errMsg
		r.snapshot.Items[i].ProcessedSeq = r.processedSeq
		r.snapshot.LastSentName = item.DisplayName
		r.snapshot.LastSentJID = item.JID
		r.snapshot.LastSentAt = sentAtStr
		r.snapshot.LastSentStatus = status
		if status == ItemSent {
			r.snapshot.Items[i].SentAt = sentAtStr
			r.snapshot.Sent++
			sentSinceBatch++
		} else {
			r.snapshot.Failed++
		}
		isLast := i == len(r.snapshot.Items)-1
		r.broadcastLocked()
		r.mu.Unlock()

		if isLast {
			continue
		}

		var waitSec int
		var note string
		if cfg.BatchSize > 0 && sentSinceBatch >= cfg.BatchSize && cfg.BatchPauseMaxSec > 0 {
			sentSinceBatch = 0
			waitSec = randomBetween(cfg.BatchPauseMinSec, cfg.BatchPauseMaxSec)
			note = fmt.Sprintf("Cool-down pause after batch (%ds)...", waitSec)
		} else {
			waitSec = randomBetween(cfg.MinDelaySec, cfg.MaxDelaySec)
			note = fmt.Sprintf("Waiting %ds before next message...", waitSec)
		}

		if aborted := r.waitCountdown(ctx, waitSec, note); aborted {
			r.mu.Lock()
			r.snapshot.State = StateAborted
			r.snapshot.NextSendInSec = 0
			r.snapshot.CurrentIndex = -1
			r.snapshot.PhaseNote = "Aborted by user"
			r.broadcastLocked()
			r.mu.Unlock()
			return
		}
	}
}

func (r *Runner) waitCountdown(ctx context.Context, totalSec int, note string) bool {
	if totalSec <= 0 {
		return false
	}
	remaining := totalSec
	for remaining > 0 {
		r.mu.Lock()
		for r.paused && ctx.Err() == nil {
			r.pauseCond.Wait()
		}
		if ctx.Err() != nil {
			r.mu.Unlock()
			return true
		}
		r.snapshot.NextSendInSec = remaining
		r.snapshot.PhaseNote = note
		r.broadcastLocked()
		r.mu.Unlock()

		select {
		case <-ctx.Done():
			return true
		case <-time.After(1 * time.Second):
		}
		remaining--
	}
	r.mu.Lock()
	r.snapshot.NextSendInSec = 0
	r.broadcastLocked()
	r.mu.Unlock()
	return false
}

func normalizeConfig(cfg Config) Config {
	if cfg.MinDelaySec < 0 {
		cfg.MinDelaySec = 0
	}
	if cfg.MaxDelaySec < cfg.MinDelaySec {
		cfg.MaxDelaySec = cfg.MinDelaySec
	}
	if cfg.BatchSize < 0 {
		cfg.BatchSize = 0
	}
	if cfg.BatchPauseMinSec < 0 {
		cfg.BatchPauseMinSec = 0
	}
	if cfg.BatchPauseMaxSec < cfg.BatchPauseMinSec {
		cfg.BatchPauseMaxSec = cfg.BatchPauseMinSec
	}
	return cfg
}

func randomBetween(minV, maxV int) int {
	if maxV <= minV {
		return minV
	}
	return minV + rand.IntN(maxV-minV+1)
}
