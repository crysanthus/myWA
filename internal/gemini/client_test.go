package gemini

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"mywa/internal/db"
)

func TestDailyCacheAndRegenerate(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	store, err := db.Open(filepath.Join(tmp, "mywa.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()

	cfg := db.DefaultSettings()
	cfg.GeminiAPIKey = "test-api-key"
	cfg.GeminiModel = "gemini-3.1-flash-image"
	if err := store.SaveSettings(ctx, cfg, false); err != nil {
		t.Fatalf("save settings: %v", err)
	}

	var calls atomic.Int32
	fakePNG := []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n', 1, 2, 3, 4}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Header.Get("x-goog-api-key") != "test-api-key" {
			t.Fatalf("missing x-goog-api-key header")
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"candidates": []any{
				map[string]any{
					"content": map[string]any{
						"parts": []any{
							map[string]any{
								"inlineData": map[string]any{
									"mimeType": "image/png",
									"data":     base64.StdEncoding.EncodeToString(fakePNG),
								},
							},
						},
					},
				},
			},
		})
	}))
	defer srv.Close()

	mediaDir := filepath.Join(tmp, "media")
	cli := NewClient(store, mediaDir)
	cli.baseURL = srv.URL

	now := time.Date(2026, 12, 3, 8, 30, 0, 0, time.Local)
	res1, err := cli.GetOrGenerateDaily(ctx, "Morning sunrise", false, now)
	if err != nil {
		t.Fatalf("first generate failed: %v", err)
	}
	if res1.Cached || calls.Load() != 1 {
		t.Fatalf("expected fresh generation on first call, cached=%v calls=%d", res1.Cached, calls.Load())
	}

	// Second call same day without force should hit cache without calling API.
	res2, err := cli.GetOrGenerateDaily(ctx, "", false, now)
	if err != nil {
		t.Fatalf("cached fetch failed: %v", err)
	}
	if !res2.Cached || calls.Load() != 1 {
		t.Fatalf("expected cache hit on second call, cached=%v calls=%d", res2.Cached, calls.Load())
	}

	// Force regenerate should invoke API again.
	res3, err := cli.GetOrGenerateDaily(ctx, "", true, now)
	if err != nil {
		t.Fatalf("force regenerate failed: %v", err)
	}
	if res3.Cached || calls.Load() != 2 {
		t.Fatalf("expected API call on regenerate, cached=%v calls=%d", res3.Cached, calls.Load())
	}

	if _, err := os.Stat(filepath.Join(mediaDir, res3.Filename)); err != nil {
		t.Fatalf("expected cached image file on disk: %v", err)
	}
}
