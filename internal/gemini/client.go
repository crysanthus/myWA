package gemini

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"mywa/internal/db"
	"mywa/internal/template"
)

const defaultBaseURL = "https://generativelanguage.googleapis.com"

// Client calls the Gemini REST API for daily greeting image generation.
type Client struct {
	store      *db.Store
	mediaDir   string
	baseURL    string
	httpClient *http.Client
}

// NewClient creates a Gemini client storing cached daily images in mediaDir.
func NewClient(store *db.Store, mediaDir string) *Client {
	return &Client{
		store:      store,
		mediaDir:   mediaDir,
		baseURL:    defaultBaseURL,
		httpClient: &http.Client{Timeout: 90 * time.Second},
	}
}

// DailyResult is returned when checking or generating today's AI image.
type DailyResult struct {
	DateKey  string `json:"date_key"`
	Filename string `json:"filename"`
	MimeType string `json:"mime_type"`
	Prompt   string `json:"prompt"`
	Model    string `json:"model"`
	Cached   bool   `json:"cached"`
}

// GetToday returns today's cached AI image if present on disk.
func (c *Client) GetToday(ctx context.Context, now time.Time) (*DailyResult, error) {
	if now.IsZero() {
		now = time.Now()
	}
	dateKey := now.Format("2006-01-02")
	rec, err := c.store.GetAIImage(ctx, dateKey)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		return nil, err
	}
	fullPath := filepath.Join(c.mediaDir, filepath.Base(rec.FilePath))
	if _, err := os.Stat(fullPath); err != nil {
		return nil, nil
	}
	return &DailyResult{
		DateKey:  rec.DateKey,
		Filename: filepath.Base(rec.FilePath),
		MimeType: rec.MimeType,
		Prompt:   rec.Prompt,
		Model:    rec.Model,
		Cached:   true,
	}, nil
}

// GetOrGenerateDaily returns today's cached image, or generates a new one if missing or forceRegenerate is true.
func (c *Client) GetOrGenerateDaily(ctx context.Context, promptOverride string, forceRegenerate bool, now time.Time) (*DailyResult, error) {
	if now.IsZero() {
		now = time.Now()
	}
	if !forceRegenerate {
		existing, err := c.GetToday(ctx, now)
		if err != nil {
			return nil, err
		}
		if existing != nil {
			return existing, nil
		}
	}

	settings, err := c.store.GetSettings(ctx)
	if err != nil {
		return nil, err
	}
	apiKey := strings.TrimSpace(settings.GeminiAPIKey)
	if apiKey == "" {
		return nil, errors.New("Gemini API key is not configured. Add your Google AI Studio API key in Settings (or paste an image directly from gemini.google.com).")
	}

	model := strings.TrimSpace(settings.GeminiModel)
	if model == "" {
		model = db.DefaultSettings().GeminiModel
	}
	rawPrompt := strings.TrimSpace(promptOverride)
	if rawPrompt == "" {
		rawPrompt = settings.GeminiDailyPrompt
	}
	renderedPrompt := template.RenderPrompt(rawPrompt, now)

	imgBytes, mimeType, err := c.generateImage(ctx, apiKey, model, renderedPrompt, settings.GeminiAspectRatio)
	if err != nil {
		return nil, err
	}

	if err := os.MkdirAll(c.mediaDir, 0o700); err != nil {
		return nil, fmt.Errorf("create media dir: %w", err)
	}
	dateKey := now.Format("2006-01-02")
	ext := extensionForMime(mimeType)
	filename := fmt.Sprintf("ai-%s%s", dateKey, ext)
	fullPath := filepath.Join(c.mediaDir, filename)

	// Remove any older extension variant for today to keep media dir tidy.
	for _, oldExt := range []string{".png", ".jpg", ".webp"} {
		if oldExt != ext {
			_ = os.Remove(filepath.Join(c.mediaDir, fmt.Sprintf("ai-%s%s", dateKey, oldExt)))
		}
	}
	if err := os.WriteFile(fullPath, imgBytes, 0o600); err != nil {
		return nil, fmt.Errorf("save generated image: %w", err)
	}

	if err := c.store.UpsertAIImage(ctx, db.AIImage{
		DateKey:  dateKey,
		Prompt:   renderedPrompt,
		Model:    model,
		FilePath: filename,
		MimeType: mimeType,
	}); err != nil {
		return nil, err
	}

	return &DailyResult{
		DateKey:  dateKey,
		Filename: filename,
		MimeType: mimeType,
		Prompt:   renderedPrompt,
		Model:    model,
		Cached:   false,
	}, nil
}

func (c *Client) generateImage(ctx context.Context, apiKey, model, prompt, aspectRatio string) ([]byte, string, error) {
	status, body, err := c.callGenerateContent(ctx, apiKey, model, prompt, aspectRatio)
	if err != nil {
		return nil, "", err
	}

	// Some Gemini image models reject imageConfig; retry once without imageConfig if so.
	if status == http.StatusBadRequest && aspectRatio != "" && strings.Contains(string(body), "imageConfig") {
		status, body, err = c.callGenerateContent(ctx, apiKey, model, prompt, "")
		if err != nil {
			return nil, "", err
		}
	}

	if status < 200 || status >= 300 {
		return nil, "", formatAPIError(status, body, model)
	}

	imgBytes, mimeType, err := extractInlineImage(body)
	if err != nil {
		return nil, "", err
	}
	return imgBytes, mimeType, nil
}

func (c *Client) callGenerateContent(ctx context.Context, apiKey, model, prompt, aspectRatio string) (int, []byte, error) {
	genCfg := map[string]any{
		"responseModalities": []string{"TEXT", "IMAGE"},
	}
	if strings.TrimSpace(aspectRatio) != "" {
		genCfg["imageConfig"] = map[string]any{
			"aspectRatio": strings.TrimSpace(aspectRatio),
		}
	}

	payload := map[string]any{
		"contents": []any{
			map[string]any{
				"parts": []any{
					map[string]any{"text": prompt},
				},
			},
		},
		"generationConfig": genCfg,
	}

	rawReq, err := json.Marshal(payload)
	if err != nil {
		return 0, nil, err
	}

	endpoint := fmt.Sprintf("%s/v1beta/models/%s:generateContent", strings.TrimRight(c.baseURL, "/"), model)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(rawReq))
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("x-goog-api-key", apiKey)

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return 0, nil, fmt.Errorf("request Gemini API: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 25<<20))
	if err != nil {
		return resp.StatusCode, nil, fmt.Errorf("read Gemini response: %w", err)
	}
	return resp.StatusCode, body, nil
}

type geminiResponse struct {
	Candidates []struct {
		Content struct {
			Parts []struct {
				Text           string      `json:"text"`
				InlineData     *inlineData `json:"inlineData"`
				InlineDataSnak *inlineData `json:"inline_data"`
			} `json:"parts"`
		} `json:"content"`
	} `json:"candidates"`
	Error *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
		Status  string `json:"status"`
	} `json:"error"`
}

type inlineData struct {
	MimeType     string `json:"mimeType"`
	MimeTypeSnak string `json:"mime_type"`
	Data         string `json:"data"`
}

func extractInlineImage(body []byte) ([]byte, string, error) {
	var parsed geminiResponse
	if err := json.Unmarshal(body, &parsed); err != nil {
		return nil, "", fmt.Errorf("decode Gemini JSON: %w", err)
	}
	for _, cand := range parsed.Candidates {
		for _, part := range cand.Content.Parts {
			id := part.InlineData
			if id == nil {
				id = part.InlineDataSnak
			}
			if id == nil || strings.TrimSpace(id.Data) == "" {
				continue
			}
			decoded, err := base64.StdEncoding.DecodeString(id.Data)
			if err != nil {
				return nil, "", fmt.Errorf("decode base64 image: %w", err)
			}
			mimeType := id.MimeType
			if mimeType == "" {
				mimeType = id.MimeTypeSnak
			}
			if mimeType == "" {
				mimeType = http.DetectContentType(decoded)
			}
			return decoded, mimeType, nil
		}
	}
	return nil, "", errors.New("Gemini response did not include an image. Try another image-capable model ID in Settings (e.g., gemini-3.1-flash-image or gemini-2.5-flash-image).")
}

func formatAPIError(status int, body []byte, model string) error {
	var parsed geminiResponse
	_ = json.Unmarshal(body, &parsed)
	msg := strings.TrimSpace(string(body))
	if parsed.Error != nil && parsed.Error.Message != "" {
		msg = parsed.Error.Message
	}

	switch status {
	case http.StatusUnauthorized, http.StatusForbidden:
		return fmt.Errorf("Gemini API auth/permission error (%d): %s. Verify your AI Studio API key in Settings.", status, msg)
	case http.StatusTooManyRequests:
		return fmt.Errorf("Gemini API quota exceeded (429) for model %q: %s. Free-tier image generation quota may be 0 on this project/model; check Google AI Studio quota/billing or paste an image from gemini.google.com.", model, msg)
	case http.StatusNotFound:
		return fmt.Errorf("Gemini model %q not found (404): %s. Try updating the Model ID in Settings.", model, msg)
	default:
		return fmt.Errorf("Gemini API error (%d): %s", status, msg)
	}
}

func extensionForMime(mimeType string) string {
	switch strings.ToLower(strings.TrimSpace(mimeType)) {
	case "image/jpeg", "image/jpg":
		return ".jpg"
	case "image/webp":
		return ".webp"
	default:
		return ".png"
	}
}
