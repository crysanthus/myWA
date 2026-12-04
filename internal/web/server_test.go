package web

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"mywa/internal/db"
	"mywa/internal/gemini"
	"mywa/internal/scheduler"
	"mywa/internal/version"
	"mywa/internal/wa"
)

func TestServerCSRFAndListPreviewFlow(t *testing.T) {
	tmp := t.TempDir()
	store, err := db.Open(filepath.Join(tmp, "mywa.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer store.Close()

	mediaDir := filepath.Join(tmp, "media")
	geminiCli := gemini.NewClient(store, mediaDir)
	runner := scheduler.NewRunner(nil, store)

	srv, err := NewServer(store, nil, geminiCli, runner, tmp, mediaDir)
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}

	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	// GET index should include app title and injected CSRF token.
	resp, err := http.Get(ts.URL + "/")
	if err != nil {
		t.Fatalf("GET /: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on /, got %d", resp.StatusCode)
	}

	// GET /styles.css should enforce [hidden] { display: none !important; }.
	cssResp, err := http.Get(ts.URL + "/styles.css")
	if err != nil {
		t.Fatalf("GET /styles.css: %v", err)
	}
	cssBytes, err := io.ReadAll(cssResp.Body)
	cssResp.Body.Close()
	if err != nil {
		t.Fatalf("read /styles.css: %v", err)
	}
	if cssResp.StatusCode != http.StatusOK || !strings.Contains(string(cssBytes), "[hidden]") {
		t.Fatalf("expected /styles.css 200 containing [hidden], got %d", cssResp.StatusCode)
	}

	// GET /favicon.svg and /logo.svg should serve image/svg+xml assets.
	for _, asset := range []string{"/favicon.svg", "/logo.svg"} {
		svgResp, err := http.Get(ts.URL + asset)
		if err != nil {
			t.Fatalf("GET %s: %v", asset, err)
		}
		svgBytes, err := io.ReadAll(svgResp.Body)
		svgResp.Body.Close()
		if err != nil {
			t.Fatalf("read %s: %v", asset, err)
		}
		ct := svgResp.Header.Get("Content-Type")
		if svgResp.StatusCode != http.StatusOK || !strings.Contains(ct, "image/svg+xml") || !strings.Contains(string(svgBytes), "<svg") {
			t.Fatalf("unexpected response for %s: status=%d content-type=%q", asset, svgResp.StatusCode, ct)
		}
	}

	// POST without CSRF token must be rejected.
	unauthReq, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/lists", bytes.NewBufferString(`{"name":"Test"}`))
	unauthResp, err := http.DefaultClient.Do(unauthReq)
	if err != nil {
		t.Fatalf("unauth POST: %v", err)
	}
	unauthResp.Body.Close()
	if unauthResp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 without token, got %d", unauthResp.StatusCode)
	}

	// POST with CSRF token succeeds.
	req, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/lists", bytes.NewBufferString(`{"name":"VIP"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-MyWA-Token", srv.CSRFToken())
	createResp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("auth POST: %v", err)
	}
	defer createResp.Body.Close()
	if createResp.StatusCode != http.StatusCreated {
		t.Fatalf("expected 201, got %d", createResp.StatusCode)
	}
	var created db.List
	if err := json.NewDecoder(createResp.Body).Decode(&created); err != nil {
		t.Fatalf("decode list: %v", err)
	}
	if created.Name != "VIP" {
		t.Fatalf("expected list name VIP, got %q", created.Name)
	}

	// GET /api/wa/avatar should return 400 when missing jid and 404 when unavailable.
	badAvatarResp, err := http.Get(ts.URL + "/api/wa/avatar")
	if err != nil {
		t.Fatalf("GET /api/wa/avatar: %v", err)
	}
	badAvatarResp.Body.Close()
	if badAvatarResp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 for missing jid, got %d", badAvatarResp.StatusCode)
	}
	missAvatarResp, err := http.Get(ts.URL + "/api/wa/avatar?jid=15550001234@s.whatsapp.net")
	if err != nil {
		t.Fatalf("GET /api/wa/avatar?jid=...: %v", err)
	}
	missAvatarResp.Body.Close()
	if missAvatarResp.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404 when waMgr nil, got %d", missAvatarResp.StatusCode)
	}

	// PUT + GET /api/compose-state should persist selections and drop missing media files.
	csReq, _ := http.NewRequest(http.MethodPut, ts.URL+"/api/compose-state", bytes.NewBufferString(`{
		"selected_list_ids": [1, 2],
		"media_filename": "missing-file.png",
		"media_mime": "image/png",
		"media_source": "uploaded",
		"greeting_text": "Hi {{name}}!"
	}`))
	csReq.Header.Set("Content-Type", "application/json")
	csReq.Header.Set("X-MyWA-Token", srv.CSRFToken())
	csPutResp, err := http.DefaultClient.Do(csReq)
	if err != nil {
		t.Fatalf("PUT /api/compose-state: %v", err)
	}
	csPutResp.Body.Close()
	if csPutResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on PUT /api/compose-state, got %d", csPutResp.StatusCode)
	}

	csGetResp, err := http.Get(ts.URL + "/api/compose-state")
	if err != nil {
		t.Fatalf("GET /api/compose-state: %v", err)
	}
	defer csGetResp.Body.Close()
	var gotCS db.ComposeState
	if err := json.NewDecoder(csGetResp.Body).Decode(&gotCS); err != nil {
		t.Fatalf("decode compose state: %v", err)
	}
	if !gotCS.HasSaved || len(gotCS.SelectedListIDs) != 2 || gotCS.GreetingText != "Hi {{name}}!" || gotCS.MediaFilename != "" {
		t.Fatalf("unexpected compose state: %+v", gotCS)
	}
}

func TestAutoShutdownWhenLastSSECloses(t *testing.T) {
	tmp := t.TempDir()
	store, err := db.Open(filepath.Join(tmp, "mywa.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer store.Close()

	mediaDir := filepath.Join(tmp, "media")
	geminiCli := gemini.NewClient(store, mediaDir)
	runner := scheduler.NewRunner(nil, store)

	srv, err := NewServer(store, nil, geminiCli, runner, tmp, mediaDir)
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}

	shutCh := make(chan struct{}, 1)
	srv.SetShutdownHook(80*time.Millisecond, func() {
		select {
		case shutCh <- struct{}{}:
		default:
		}
	})

	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	// First connection closes, then a second reconnects within grace window (simulating refresh).
	ctx1, cancel1 := context.WithCancel(context.Background())
	req1, _ := http.NewRequestWithContext(ctx1, http.MethodGet, ts.URL+"/api/events", nil)
	resp1, err := http.DefaultClient.Do(req1)
	if err != nil {
		t.Fatalf("SSE 1: %v", err)
	}
	cancel1()
	resp1.Body.Close()

	// Reconnect within grace period (20ms < 80ms) -> must cancel shutdown.
	time.Sleep(20 * time.Millisecond)
	ctx2, cancel2 := context.WithCancel(context.Background())
	req2, _ := http.NewRequestWithContext(ctx2, http.MethodGet, ts.URL+"/api/events", nil)
	resp2, err := http.DefaultClient.Do(req2)
	if err != nil {
		t.Fatalf("SSE 2: %v", err)
	}

	select {
	case <-shutCh:
		cancel2()
		resp2.Body.Close()
		t.Fatalf("shutdown should have been canceled by reconnect")
	case <-time.After(120 * time.Millisecond):
	}

	// Closing the last SSE tab should trigger shutdown after grace period.
	cancel2()
	resp2.Body.Close()

	select {
	case <-shutCh:
	case <-time.After(1 * time.Second):
		t.Fatalf("expected auto-shutdown after last SSE client closed")
	}
}

func TestWATraceEndpointsAndCSRF(t *testing.T) {
	tmp := t.TempDir()
	store, err := db.Open(filepath.Join(tmp, "mywa.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer store.Close()

	waMgr, err := wa.NewManager(filepath.Join(tmp, "session.db"))
	if err != nil {
		t.Fatalf("wa.NewManager: %v", err)
	}
	defer waMgr.Close()

	mediaDir := filepath.Join(tmp, "media")
	geminiCli := gemini.NewClient(store, mediaDir)
	runner := scheduler.NewRunner(waMgr, store)

	srv, err := NewServer(store, waMgr, geminiCli, runner, tmp, mediaDir)
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}

	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	// GET /api/wa/trace returns default INFO level.
	resp, err := http.Get(ts.URL + "/api/wa/trace")
	if err != nil {
		t.Fatalf("GET /api/wa/trace: %v", err)
	}
	var got struct {
		Level   string          `json:"level"`
		Entries []wa.TraceEntry `json:"entries"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&got); err != nil {
		resp.Body.Close()
		t.Fatalf("decode trace get: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || got.Level != "INFO" {
		t.Fatalf("unexpected trace get: status=%d body=%+v", resp.StatusCode, got)
	}

	// POST /api/wa/trace without CSRF token is rejected.
	unauthReq, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/wa/trace", bytes.NewBufferString(`{"level":"DEBUG"}`))
	unauthResp, err := http.DefaultClient.Do(unauthReq)
	if err != nil {
		t.Fatalf("unauth trace post: %v", err)
	}
	unauthResp.Body.Close()
	if unauthResp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 without token, got %d", unauthResp.StatusCode)
	}

	// POST /api/wa/trace with CSRF token updates level to DEBUG.
	setReq, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/wa/trace", bytes.NewBufferString(`{"level":"DEBUG"}`))
	setReq.Header.Set("Content-Type", "application/json")
	setReq.Header.Set("X-MyWA-Token", srv.CSRFToken())
	setResp, err := http.DefaultClient.Do(setReq)
	if err != nil {
		t.Fatalf("POST /api/wa/trace level: %v", err)
	}
	if err := json.NewDecoder(setResp.Body).Decode(&got); err != nil {
		setResp.Body.Close()
		t.Fatalf("decode trace post: %v", err)
	}
	setResp.Body.Close()
	if setResp.StatusCode != http.StatusOK || got.Level != "DEBUG" {
		t.Fatalf("expected level DEBUG, got status=%d level=%q", setResp.StatusCode, got.Level)
	}

	// POST /api/wa/trace clear empties trace entries.
	clrReq, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/wa/trace", bytes.NewBufferString(`{"action":"clear"}`))
	clrReq.Header.Set("Content-Type", "application/json")
	clrReq.Header.Set("X-MyWA-Token", srv.CSRFToken())
	clrResp, err := http.DefaultClient.Do(clrReq)
	if err != nil {
		t.Fatalf("POST /api/wa/trace clear: %v", err)
	}
	if err := json.NewDecoder(clrResp.Body).Decode(&got); err != nil {
		clrResp.Body.Close()
		t.Fatalf("decode trace clear: %v", err)
	}
	clrResp.Body.Close()
	if clrResp.StatusCode != http.StatusOK || len(got.Entries) != 0 {
		t.Fatalf("expected 0 entries after clear, got status=%d entries=%d", clrResp.StatusCode, len(got.Entries))
	}
}

func TestStaticAssetsMIMECacheAndCrossBrowserCSS(t *testing.T) {
	tmp := t.TempDir()
	store, err := db.Open(filepath.Join(tmp, "mywa.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer store.Close()

	mediaDir := filepath.Join(tmp, "media")
	geminiCli := gemini.NewClient(store, mediaDir)
	runner := scheduler.NewRunner(nil, store)

	srv, err := NewServer(store, nil, geminiCli, runner, tmp, mediaDir)
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}

	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	type assetCheck struct {
		path string
		mime string
	}
	for _, tc := range []assetCheck{
		{path: "/styles.css", mime: "text/css"},
		{path: "/app.js", mime: "text/javascript"},
		{path: "/favicon.svg", mime: "image/svg+xml"},
		{path: "/logo.svg", mime: "image/svg+xml"},
	} {
		resp, err := http.Get(ts.URL + tc.path)
		if err != nil {
			t.Fatalf("GET %s: %v", tc.path, err)
		}
		body, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		if err != nil {
			t.Fatalf("read %s: %v", tc.path, err)
		}
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET %s status=%d", tc.path, resp.StatusCode)
		}
		if ct := resp.Header.Get("Content-Type"); !strings.Contains(ct, tc.mime) {
			t.Fatalf("GET %s Content-Type=%q, want substring %q", tc.path, ct, tc.mime)
		}
		if cc := resp.Header.Get("Cache-Control"); cc != "no-cache" {
			t.Fatalf("GET %s Cache-Control=%q, want no-cache", tc.path, cc)
		}
		if tc.path == "/styles.css" {
			css := string(body)
			for _, forbidden := range []string{"light-dark(", "&:has("} {
				if strings.Contains(css, forbidden) {
					t.Fatalf("styles.css must not contain %q", forbidden)
				}
			}
			for _, required := range []string{
				"@media (prefers-color-scheme: dark)",
				`:root[data-theme="dark"]`,
				`:root[data-theme="light"]`,
				"@media (forced-colors: active)",
				"@media (prefers-contrast: more)",
				"-webkit-mask:",
				"@supports not selector(:popover-open)",
			} {
				if !strings.Contains(css, required) {
					t.Fatalf("styles.css missing required cross-browser rule %q", required)
				}
			}
		}
	}

	docsCSSBytes, err := os.ReadFile(filepath.Join("..", "..", "docs", "styles.css"))
	if err != nil {
		t.Fatalf("read docs/styles.css: %v", err)
	}
	docsCSS := string(docsCSSBytes)
	for _, forbidden := range []string{"light-dark(", "&:has("} {
		if strings.Contains(docsCSS, forbidden) {
			t.Fatalf("docs/styles.css must not contain %q", forbidden)
		}
	}
	for _, required := range []string{
		"@media (prefers-color-scheme: dark)",
		"@media (forced-colors: active)",
		"@media (prefers-contrast: more)",
		"-webkit-backdrop-filter:",
	} {
		if !strings.Contains(docsCSS, required) {
			t.Fatalf("docs/styles.css missing required cross-browser rule %q", required)
		}
	}
}

func TestHistoryReturnsRFC3339UTCTimestamps(t *testing.T) {
	tmp := t.TempDir()
	store, err := db.Open(filepath.Join(tmp, "mywa.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer store.Close()

	if err := store.AddSendLog(context.Background(), db.SendLog{
		CampaignID:   "cmp-history-test",
		DateKey:      "2026-12-04",
		JID:          "15550001234@s.whatsapp.net",
		DisplayName:  "Alice",
		RenderedText: "Good morning Alice!",
		Status:       "sent",
	}); err != nil {
		t.Fatalf("AddSendLog: %v", err)
	}

	mediaDir := filepath.Join(tmp, "media")
	geminiCli := gemini.NewClient(store, mediaDir)
	runner := scheduler.NewRunner(nil, store)

	srv, err := NewServer(store, nil, geminiCli, runner, tmp, mediaDir)
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}

	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	resp, err := http.Get(ts.URL + "/api/history")
	if err != nil {
		t.Fatalf("GET /api/history: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/history status=%d", resp.StatusCode)
	}

	var payload struct {
		Logs []db.SendLog `json:"logs"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		t.Fatalf("decode history: %v", err)
	}
	if len(payload.Logs) != 1 {
		t.Fatalf("expected 1 history log, got %d", len(payload.Logs))
	}
	createdAt := payload.Logs[0].CreatedAt
	if !strings.HasSuffix(createdAt, "Z") {
		t.Fatalf("expected RFC3339 UTC created_at ending in Z, got %q", createdAt)
	}
	if _, err := time.Parse(time.RFC3339, createdAt); err != nil {
		t.Fatalf("expected parseable RFC3339 created_at, got %q: %v", createdAt, err)
	}
}

func TestUpdateCheckEndpoint(t *testing.T) {
	mockRelease := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"tag_name":     "v1.2.0",
			"name":         "myWA v1.2.0",
			"body":         "New update features",
			"html_url":     "https://github.com/crysanthus/myWA/releases/tag/v1.2.0",
			"published_at": "2026-12-05T08:00:00Z",
			"draft":        false,
			"prerelease":   false,
		})
	}))
	defer mockRelease.Close()

	tmp := t.TempDir()
	store, err := db.Open(filepath.Join(tmp, "mywa.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer store.Close()

	mediaDir := filepath.Join(tmp, "media")
	geminiCli := gemini.NewClient(store, mediaDir)
	runner := scheduler.NewRunner(nil, store)

	srv, err := NewServer(store, nil, geminiCli, runner, tmp, mediaDir)
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	srv.SetUpdateChecker(version.NewCheckerWithURL("1.1.0", mockRelease.URL, mockRelease.Client()))

	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	resp, err := http.Get(ts.URL + "/api/update")
	if err != nil {
		t.Fatalf("GET /api/update: %v", err)
	}
	var got version.UpdateInfo
	if err := json.NewDecoder(resp.Body).Decode(&got); err != nil {
		resp.Body.Close()
		t.Fatalf("decode update info: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !got.UpdateAvailable || got.CurrentVersion != "1.1.0" || got.LatestVersion != "1.2.0" {
		t.Fatalf("unexpected /api/update response: status=%d info=%+v", resp.StatusCode, got)
	}
	if got.ReleaseURL != "https://github.com/crysanthus/myWA/releases/tag/v1.2.0" || got.ReleaseNotes != "New update features" {
		t.Fatalf("unexpected release metadata: %+v", got)
	}

	// Same version as latest should report update_available: false.
	srv.SetUpdateChecker(version.NewCheckerWithURL("1.2.0", mockRelease.URL, mockRelease.Client()))
	resp2, err := http.Get(ts.URL + "/api/update")
	if err != nil {
		t.Fatalf("GET /api/update (same version): %v", err)
	}
	var got2 version.UpdateInfo
	if err := json.NewDecoder(resp2.Body).Decode(&got2); err != nil {
		resp2.Body.Close()
		t.Fatalf("decode update info 2: %v", err)
	}
	resp2.Body.Close()
	if resp2.StatusCode != http.StatusOK || got2.UpdateAvailable || got2.LatestVersion != "1.2.0" {
		t.Fatalf("expected update_available=false when current==latest, got status=%d info=%+v", resp2.StatusCode, got2)
	}
}
