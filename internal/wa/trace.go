package wa

import (
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	waLog "go.mau.fi/whatsmeow/util/log"
)

const maxTraceEntries = 500

// TraceEntry represents a single captured whatsmeow or myWA protocol log entry.
type TraceEntry struct {
	Time   string `json:"time"`
	Level  string `json:"level"`
	Module string `json:"module"`
	Msg    string `json:"msg"`
}

// TraceBuffer stores a thread-safe ring buffer of WhatsApp protocol logs and
// exposes a whatsmeow-compatible waLog.Logger adapter.
type TraceBuffer struct {
	mu         sync.RWMutex
	entries    []TraceEntry
	level      string
	echoStdout bool
}

// NewTraceBuffer creates a TraceBuffer initialized with the given level ("DEBUG", "INFO", "WARN", "ERROR").
func NewTraceBuffer(level string, echoStdout bool) *TraceBuffer {
	tb := &TraceBuffer{
		entries:    make([]TraceEntry, 0, maxTraceEntries),
		echoStdout: echoStdout,
	}
	tb.SetLevel(level, echoStdout)
	return tb
}

func normalizeTraceLevel(level string) string {
	switch strings.ToUpper(strings.TrimSpace(level)) {
	case "DEBUG":
		return "DEBUG"
	case "WARN", "WARNING":
		return "WARN"
	case "ERROR":
		return "ERROR"
	default:
		return "INFO"
	}
}

func traceLevelRank(level string) int {
	switch normalizeTraceLevel(level) {
	case "DEBUG":
		return 1
	case "INFO":
		return 2
	case "WARN":
		return 3
	case "ERROR":
		return 4
	default:
		return 2
	}
}

// SetLevel updates the capture threshold and optionally updates stdout mirroring.
func (tb *TraceBuffer) SetLevel(level string, echoStdout ...bool) string {
	norm := normalizeTraceLevel(level)
	tb.mu.Lock()
	tb.level = norm
	if len(echoStdout) > 0 {
		tb.echoStdout = echoStdout[0]
	}
	tb.mu.Unlock()
	return norm
}

// Level returns the active trace threshold ("DEBUG", "INFO", "WARN", "ERROR").
func (tb *TraceBuffer) Level() string {
	tb.mu.RLock()
	defer tb.mu.RUnlock()
	if tb.level == "" {
		return "INFO"
	}
	return tb.level
}

// Entries returns a copy of captured trace entries in chronological order.
func (tb *TraceBuffer) Entries() []TraceEntry {
	tb.mu.RLock()
	defer tb.mu.RUnlock()
	out := make([]TraceEntry, len(tb.entries))
	copy(out, tb.entries)
	return out
}

// Clear removes all captured trace entries.
func (tb *TraceBuffer) Clear() {
	tb.mu.Lock()
	tb.entries = tb.entries[:0]
	tb.mu.Unlock()
}

// Add appends a trace entry if its severity passes the current threshold (WARN/ERROR are always stored).
func (tb *TraceBuffer) Add(level, module, msg string) {
	norm := normalizeTraceLevel(level)
	rank := traceLevelRank(norm)

	tb.mu.Lock()
	threshRank := traceLevelRank(tb.level)
	echo := tb.echoStdout
	if rank < threshRank && rank < 3 {
		tb.mu.Unlock()
		return
	}
	ts := time.Now().Format("15:04:05.000")
	entry := TraceEntry{
		Time:   ts,
		Level:  norm,
		Module: module,
		Msg:    msg,
	}
	if len(tb.entries) >= maxTraceEntries {
		copy(tb.entries, tb.entries[1:])
		tb.entries[len(tb.entries)-1] = entry
	} else {
		tb.entries = append(tb.entries, entry)
	}
	tb.mu.Unlock()

	if echo || rank >= 3 {
		fmt.Fprintf(os.Stdout, "%s [%s %s] %s\n", ts, module, norm, msg)
	}
}

// Logger returns a waLog.Logger bound to the specified module name.
func (tb *TraceBuffer) Logger(module string) waLog.Logger {
	return &traceSubLogger{buf: tb, module: module}
}

type traceSubLogger struct {
	buf    *TraceBuffer
	module string
}

func (l *traceSubLogger) Errorf(msg string, args ...any) {
	l.buf.Add("ERROR", l.module, fmt.Sprintf(msg, args...))
}

func (l *traceSubLogger) Warnf(msg string, args ...any) {
	l.buf.Add("WARN", l.module, fmt.Sprintf(msg, args...))
}

func (l *traceSubLogger) Infof(msg string, args ...any) {
	l.buf.Add("INFO", l.module, fmt.Sprintf(msg, args...))
}

func (l *traceSubLogger) Debugf(msg string, args ...any) {
	l.buf.Add("DEBUG", l.module, fmt.Sprintf(msg, args...))
}

func (l *traceSubLogger) Sub(mod string) waLog.Logger {
	next := mod
	if l.module != "" && mod != "" {
		next = l.module + "/" + mod
	} else if mod == "" {
		next = l.module
	}
	return &traceSubLogger{buf: l.buf, module: next}
}
