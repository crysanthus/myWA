package version

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestNormalize(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{in: "v1.1.0", want: "1.1.0"},
		{in: " V1.2.3 ", want: "1.2.3"},
		{in: "1.0.2", want: "1.0.2"},
		{in: "vv1.0.0", want: "v1.0.0"},
		{in: "", want: ""},
	}
	for _, tc := range cases {
		if got := Normalize(tc.in); got != tc.want {
			t.Fatalf("Normalize(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestIsNewer(t *testing.T) {
	cases := []struct {
		latest  string
		current string
		want    bool
	}{
		{latest: "v1.2.0", current: "1.1.0", want: true},
		{latest: "v2.0.0", current: "1.9.9", want: true},
		{latest: "1.1.1", current: "v1.1.0", want: true},
		{latest: "1.1.0", current: "1.1.0-rc1", want: true},
		{latest: "v1.1.0", current: "1.1.0", want: false},
		{latest: "v1.0.9", current: "1.1.0", want: false},
		{latest: "1.1.0-rc2", current: "1.1.0", want: false},
		{latest: "", current: "1.1.0", want: false},
		{latest: "invalid", current: "1.1.0", want: false},
		{latest: "1.2.0", current: "bad", want: false},
	}
	for _, tc := range cases {
		if got := IsNewer(tc.latest, tc.current); got != tc.want {
			t.Fatalf("IsNewer(%q, %q) = %v, want %v", tc.latest, tc.current, got, tc.want)
		}
	}
}

func TestCheckerDetectsNewerAndCaches(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"tag_name":     "v1.2.0",
			"name":         "myWA v1.2.0",
			"body":         "Bug fixes and improvements",
			"html_url":     "https://github.com/crysanthus/myWA/releases/tag/v1.2.0",
			"published_at": "2026-12-05T10:00:00Z",
			"draft":        false,
			"prerelease":   false,
		})
	}))
	defer srv.Close()

	c := NewCheckerWithURL("1.1.0", srv.URL, srv.Client())
	info := c.Check(context.Background())
	if !info.UpdateAvailable || info.LatestVersion != "1.2.0" || info.CurrentVersion != "1.1.0" {
		t.Fatalf("unexpected UpdateInfo: %+v", info)
	}
	if info.ReleaseURL != "https://github.com/crysanthus/myWA/releases/tag/v1.2.0" {
		t.Fatalf("unexpected ReleaseURL: %q", info.ReleaseURL)
	}

	// Second call within TTL must hit in-memory cache.
	info2 := c.Check(context.Background())
	if !info2.UpdateAvailable || hits.Load() != 1 {
		t.Fatalf("expected cached result with 1 HTTP hit, got hits=%d info=%+v", hits.Load(), info2)
	}
}

func TestCheckerIgnoresDraftPrereleaseAndHandlesErrors(t *testing.T) {
	// Up-to-date release + invalid html_url fallback
	srvUpToDate := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"tag_name":   "v1.1.0",
			"html_url":   "javascript:alert(1)",
			"body":       strings.Repeat("a", 2100),
			"draft":      false,
			"prerelease": false,
		})
	}))
	defer srvUpToDate.Close()

	c1 := NewCheckerWithURL("1.1.0", srvUpToDate.URL, srvUpToDate.Client())
	info1 := c1.Check(context.Background())
	if info1.UpdateAvailable {
		t.Fatalf("expected UpdateAvailable=false, got %+v", info1)
	}
	if info1.ReleaseURL != DefaultReleasePageURL {
		t.Fatalf("expected fallback ReleaseURL %q, got %q", DefaultReleasePageURL, info1.ReleaseURL)
	}
	if !strings.HasSuffix(info1.ReleaseNotes, "...") || len([]rune(info1.ReleaseNotes)) != 2003 {
		t.Fatalf("expected truncated release notes, got len=%d", len([]rune(info1.ReleaseNotes)))
	}

	// Draft / prerelease should be ignored
	srvDraft := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"tag_name":   "v2.0.0",
			"draft":      false,
			"prerelease": true,
		})
	}))
	defer srvDraft.Close()

	c2 := NewCheckerWithURL("1.1.0", srvDraft.URL, srvDraft.Client())
	info2 := c2.Check(context.Background())
	if info2.UpdateAvailable || info2.LatestVersion != "" {
		t.Fatalf("expected prerelease ignored, got %+v", info2)
	}

	// HTTP 500 error fallback
	srvErr := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "upstream down", http.StatusInternalServerError)
	}))
	defer srvErr.Close()

	c3 := NewCheckerWithURL("1.1.0", srvErr.URL, srvErr.Client())
	info3 := c3.Check(context.Background())
	if info3.UpdateAvailable || info3.CurrentVersion != "1.1.0" {
		t.Fatalf("expected safe fallback on 500, got %+v", info3)
	}
}
