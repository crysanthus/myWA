package db

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestStoreCRUDAndCSV(t *testing.T) {
	ctx := context.Background()
	s, err := Open(filepath.Join(t.TempDir(), "mywa.db"))
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	defer s.Close()

	lists, err := s.ListLists(ctx)
	if err != nil || len(lists) < 2 {
		t.Fatalf("expected seeded lists, got %v, err=%v", lists, err)
	}

	created, err := s.CreateList(ctx, "Family", "Home group")
	if err != nil {
		t.Fatalf("CreateList failed: %v", err)
	}

	csvIn := "jid_or_phone,display_name,salutation\n+91 98765-43210,Rahul Sharma,Rahul\n120363001@g.us,Weekend Club,folks\n"
	imported, err := s.ImportListCSV(ctx, created.ID, strings.NewReader(csvIn))
	if err != nil || imported != 2 {
		t.Fatalf("ImportListCSV got %d, err=%v", imported, err)
	}

	members, err := s.ListMembers(ctx, created.ID)
	if err != nil || len(members) != 2 {
		t.Fatalf("ListMembers got %d, err=%v", len(members), err)
	}

	if err := s.AddSendLog(ctx, SendLog{
		CampaignID:   "cmp-1",
		DateKey:      "2026-12-03",
		ListID:       &created.ID,
		JID:          "919876543210@s.whatsapp.net",
		DisplayName:  "Rahul Sharma",
		RenderedText: "Good morning Rahul!",
		HasImage:     true,
		Status:       "sent",
	}); err != nil {
		t.Fatalf("AddSendLog failed: %v", err)
	}

	sentToday, err := s.SentTodayJIDs(ctx, "2026-12-03")
	if err != nil || !sentToday["919876543210@s.whatsapp.net"] {
		t.Fatalf("expected JID marked sent today, got %+v, err=%v", sentToday, err)
	}

	logs, err := s.ListSendLogs(ctx, "2026-12-03", "", 10)
	if err != nil || len(logs) != 1 {
		t.Fatalf("ListSendLogs got %d logs, err=%v", len(logs), err)
	}
	if !strings.HasSuffix(logs[0].CreatedAt, "Z") {
		t.Fatalf("expected RFC3339 UTC CreatedAt ending in Z, got %q", logs[0].CreatedAt)
	}
	if _, err := time.Parse(time.RFC3339, logs[0].CreatedAt); err != nil {
		t.Fatalf("expected valid RFC3339 CreatedAt, got %q: %v", logs[0].CreatedAt, err)
	}

	cfg := DefaultSettings()
	cfg.GeminiAPIKey = "test-gemini-key-123456"
	if err := s.SaveSettings(ctx, cfg, false); err != nil {
		t.Fatalf("SaveSettings failed: %v", err)
	}
	loaded, err := s.GetSettings(ctx)
	if err != nil || !loaded.HasGeminiAPIKey || loaded.GeminiAPIKey != "test-gemini-key-123456" {
		t.Fatalf("unexpected settings loaded: %+v, err=%v", loaded, err)
	}

	// Empty compose state before saving
	initialCS, err := s.GetComposeState(ctx)
	if err != nil || initialCS.HasSaved {
		t.Fatalf("expected unsaved compose state, got %+v err=%v", initialCS, err)
	}

	openFalse := false
	saveCS := ComposeState{
		SelectedListIDs:  []int64{1, created.ID},
		MediaFilename:    "ai-2026-12-03.jpg",
		MediaMime:        "image/jpeg",
		MediaSource:      "Gemini AI",
		GreetingText:     "Good morning {{name}}!",
		AIPromptOverride: "Sunrise",
		TargetListsOpen:  &openFalse,
		Pacing: &ComposePacing{
			MinDelaySec: 20,
			MaxDelaySec: 50,
			BatchSize:   5,
		},
	}
	if err := s.SaveComposeState(ctx, saveCS); err != nil {
		t.Fatalf("SaveComposeState failed: %v", err)
	}
	loadedCS, err := s.GetComposeState(ctx)
	if err != nil || !loadedCS.HasSaved || len(loadedCS.SelectedListIDs) != 2 || loadedCS.MediaFilename != "ai-2026-12-03.jpg" || loadedCS.GreetingText != "Good morning {{name}}!" {
		t.Fatalf("unexpected compose state loaded: %+v err=%v", loadedCS, err)
	}
	if loadedCS.TargetListsOpen == nil || *loadedCS.TargetListsOpen != false || loadedCS.Pacing == nil || loadedCS.Pacing.MinDelaySec != 20 {
		t.Fatalf("unexpected nested compose state fields: %+v", loadedCS)
	}
}

func TestSQLiteDSNWindowsAndSpecialPaths(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{
			in:   `C:\Users\John Doe\AppData\Local\myWA\data\mywa.db`,
			want: "file:C:/Users/John Doe/AppData/Local/myWA/data/mywa.db?_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)",
		},
		{
			in:   `C:\Users\A#1\50%?dir\mywa.db`,
			want: "file:C:/Users/A%231/50%25%3Fdir/mywa.db?_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)",
		},
		{
			in:   `/home/user/myWA/data/mywa.db`,
			want: "file:/home/user/myWA/data/mywa.db?_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)",
		},
	}
	for _, tc := range cases {
		if got := SQLiteDSN(tc.in); got != tc.want {
			t.Fatalf("SQLiteDSN(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}

	specialDB := filepath.Join(t.TempDir(), "dir #1 50%", "mywa.db")
	s, err := Open(specialDB)
	if err != nil {
		t.Fatalf("Open(%q) failed: %v", specialDB, err)
	}
	defer s.Close()
	if _, err := s.CreateList(context.Background(), "Test", ""); err != nil {
		t.Fatalf("CreateList in special path failed: %v", err)
	}
}

func TestNormalizeTimestampUTC(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{in: "", want: ""},
		{in: "   ", want: ""},
		{in: "2026-12-04 02:48:23", want: "2026-12-04T02:48:23Z"},
		{in: "2026-12-04 02:48:23.123456", want: "2026-12-04T02:48:23Z"},
		{in: "2026-12-04T02:48:23", want: "2026-12-04T02:48:23Z"},
		{in: "2026-12-04T08:18:23+05:30", want: "2026-12-04T02:48:23Z"},
		{in: "2026-12-04T02:48:23Z", want: "2026-12-04T02:48:23Z"},
		{in: "not-a-timestamp", want: "not-a-timestamp"},
	}
	for _, tc := range cases {
		if got := normalizeTimestampUTC(tc.in); got != tc.want {
			t.Fatalf("normalizeTimestampUTC(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}
