package web

import (
	"bytes"
	"crypto/rand"
	"database/sql"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"mywa/internal/db"
	"mywa/internal/gemini"
	"mywa/internal/scheduler"
	"mywa/internal/template"
	"mywa/internal/version"
	"mywa/internal/wa"
)

//go:embed static/*
var staticFS embed.FS

// Server serves the embedded Web UI and localhost API endpoints.
type Server struct {
	store         *db.Store
	waMgr         *wa.Manager
	geminiCli     *gemini.Client
	runner        *scheduler.Runner
	updateChecker *version.Checker
	dataDir       string
	mediaDir  string
	csrfToken string
	mux       *http.ServeMux
	indexHTML []byte

	mu            sync.Mutex
	activeSSE     int
	shutdownTimer *time.Timer
	idleGrace     time.Duration
	autoExit      bool
	onShutdown    func()
	shutdownOnce  sync.Once
	shutdownCh    chan struct{}
}

// NewServer builds the HTTP handler with embedded assets and API routes.
func NewServer(store *db.Store, waMgr *wa.Manager, geminiCli *gemini.Client, runner *scheduler.Runner, dataDir, mediaDir string) (*Server, error) {
	tokenBytes := make([]byte, 24)
	if _, err := rand.Read(tokenBytes); err != nil {
		return nil, err
	}
	csrf := hex.EncodeToString(tokenBytes)

	rawIndex, err := staticFS.ReadFile("static/index.html")
	if err != nil {
		return nil, fmt.Errorf("read embedded index.html: %w", err)
	}
	injectedIndex := bytes.Replace(rawIndex, []byte("__MYWA_CSRF_TOKEN__"), []byte(csrf), 1)

	s := &Server{
		store:         store,
		waMgr:         waMgr,
		geminiCli:     geminiCli,
		runner:        runner,
		updateChecker: version.NewChecker(version.Current),
		dataDir:       dataDir,
		mediaDir:   mediaDir,
		csrfToken:  csrf,
		mux:        http.NewServeMux(),
		indexHTML:  injectedIndex,
		idleGrace:  4 * time.Second,
		shutdownCh: make(chan struct{}),
	}
	s.routes()
	return s, nil
}

// SetUpdateChecker overrides the release update checker (used in tests).
func (s *Server) SetUpdateChecker(c *version.Checker) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.updateChecker = c
}

// SetShutdownHook configures process shutdown when triggered explicitly or when all tabs close.
// If grace > 0, closing all active SSE tabs starts an idle shutdown timer of that duration.
func (s *Server) SetShutdownHook(grace time.Duration, fn func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.onShutdown = fn
	if grace > 0 {
		s.idleGrace = grace
		s.autoExit = true
	} else {
		s.autoExit = false
	}
}

func (s *Server) triggerShutdown() {
	s.shutdownOnce.Do(func() {
		s.mu.Lock()
		if s.shutdownTimer != nil {
			s.shutdownTimer.Stop()
			s.shutdownTimer = nil
		}
		fn := s.onShutdown
		s.mu.Unlock()

		close(s.shutdownCh)
		if fn != nil {
			fn()
		}
	})
}

// Handler returns the HTTP handler wrapped in localhost/CSRF security middleware.
func (s *Server) Handler() http.Handler {
	return s.securityMiddleware(s.mux)
}

// CSRFToken returns the per-run token (primarily for tests).
func (s *Server) CSRFToken() string {
	return s.csrfToken
}

func (s *Server) routes() {
	sub, _ := fs.Sub(staticFS, "static")
	fileSrv := http.FileServer(http.FS(sub))

	s.mux.HandleFunc("GET /", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/" || r.URL.Path == "/index.html" {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Header().Set("Cache-Control", "no-store")
			_, _ = w.Write(s.indexHTML)
			return
		}
		switch strings.ToLower(filepath.Ext(r.URL.Path)) {
		case ".css":
			w.Header().Set("Content-Type", "text/css; charset=utf-8")
			w.Header().Set("Cache-Control", "no-cache")
		case ".js":
			w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
			w.Header().Set("Cache-Control", "no-cache")
		case ".svg":
			w.Header().Set("Content-Type", "image/svg+xml")
			w.Header().Set("Cache-Control", "no-cache")
		}
		fileSrv.ServeHTTP(w, r)
	})

	s.mux.HandleFunc("GET /api/events", s.handleSSE)
	s.mux.HandleFunc("GET /api/status", s.handleStatus)
	s.mux.HandleFunc("GET /api/update", s.handleUpdateCheck)

	s.mux.HandleFunc("POST /api/wa/connect", s.handleWAConnect)
	s.mux.HandleFunc("POST /api/wa/disconnect", s.handleWADisconnect)
	s.mux.HandleFunc("POST /api/wa/logout", s.handleWALogout)
	s.mux.HandleFunc("GET /api/wa/directory", s.handleWADirectory)
	s.mux.HandleFunc("GET /api/wa/avatar", s.handleWAAvatar)
	s.mux.HandleFunc("GET /api/wa/trace", s.handleWATraceGet)
	s.mux.HandleFunc("POST /api/wa/trace", s.handleWATracePost)

	s.mux.HandleFunc("GET /api/lists", s.handleListsGet)
	s.mux.HandleFunc("POST /api/lists", s.handleListsCreate)
	s.mux.HandleFunc("PUT /api/lists/{id}", s.handleListsUpdate)
	s.mux.HandleFunc("DELETE /api/lists/{id}", s.handleListsDelete)

	s.mux.HandleFunc("GET /api/lists/{id}/members", s.handleMembersGet)
	s.mux.HandleFunc("POST /api/lists/{id}/members", s.handleMembersUpsert)
	s.mux.HandleFunc("PUT /api/lists/{id}/members/{memberId}", s.handleMemberUpdate)
	s.mux.HandleFunc("DELETE /api/lists/{id}/members/{memberId}", s.handleMemberDelete)
	s.mux.HandleFunc("POST /api/lists/{id}/import-csv", s.handleImportCSV)
	s.mux.HandleFunc("GET /api/lists/{id}/export-csv", s.handleExportCSV)

	s.mux.HandleFunc("GET /api/templates", s.handleTemplatesGet)
	s.mux.HandleFunc("POST /api/templates", s.handleTemplatesSave)
	s.mux.HandleFunc("DELETE /api/templates/{id}", s.handleTemplatesDelete)

	s.mux.HandleFunc("GET /api/settings", s.handleSettingsGet)
	s.mux.HandleFunc("PUT /api/settings", s.handleSettingsSave)
	s.mux.HandleFunc("GET /api/compose-state", s.handleComposeStateGet)
	s.mux.HandleFunc("PUT /api/compose-state", s.handleComposeStateSave)

	s.mux.HandleFunc("GET /api/ai/today", s.handleAIToday)
	s.mux.HandleFunc("POST /api/ai/generate", s.handleAIGenerate)

	s.mux.HandleFunc("POST /api/media/upload", s.handleMediaUpload)
	s.mux.HandleFunc("GET /api/media/{filename}", s.handleMediaGet)

	s.mux.HandleFunc("POST /api/campaign/preview", s.handleCampaignPreview)
	s.mux.HandleFunc("POST /api/campaign/start", s.handleCampaignStart)
	s.mux.HandleFunc("POST /api/campaign/pause", s.handleCampaignPause)
	s.mux.HandleFunc("POST /api/campaign/resume", s.handleCampaignResume)
	s.mux.HandleFunc("POST /api/campaign/abort", s.handleCampaignAbort)
	s.mux.HandleFunc("POST /api/campaign/retry-failed", s.handleCampaignRetry)

	s.mux.HandleFunc("GET /api/history", s.handleHistory)
	s.mux.HandleFunc("POST /api/shutdown", s.handleShutdown)
}

func (s *Server) securityMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !isLoopbackHost(r.Host) {
			http.Error(w, "forbidden host", http.StatusForbidden)
			return
		}
		if r.Method == http.MethodPost || r.Method == http.MethodPut || r.Method == http.MethodDelete || r.Method == http.MethodPatch {
			if r.Header.Get("X-MyWA-Token") != s.csrfToken {
				writeError(w, http.StatusForbidden, "missing or invalid X-MyWA-Token")
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

func isLoopbackHost(host string) bool {
	if host == "" {
		return true
	}
	h := host
	if parsedHost, _, err := net.SplitHostPort(host); err == nil {
		h = parsedHost
	}
	h = strings.Trim(h, "[]")
	return h == "127.0.0.1" || h == "localhost" || h == "::1"
}

func (s *Server) handleSSE(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")

	s.mu.Lock()
	s.activeSSE++
	if s.shutdownTimer != nil {
		s.shutdownTimer.Stop()
		s.shutdownTimer = nil
	}
	s.mu.Unlock()

	defer func() {
		s.mu.Lock()
		s.activeSSE--
		if s.activeSSE <= 0 && s.autoExit && s.onShutdown != nil {
			if s.shutdownTimer != nil {
				s.shutdownTimer.Stop()
			}
			s.shutdownTimer = time.AfterFunc(s.idleGrace, s.triggerShutdown)
		}
		s.mu.Unlock()
	}()

	var waCh <-chan wa.ConnectionState
	var unsubWA func()
	if s.waMgr != nil {
		waCh, unsubWA = s.waMgr.Subscribe()
		defer unsubWA()
	}

	qCh, unsubQ := s.runner.Subscribe()
	defer unsubQ()

	sendEvent := func(name string, v any) {
		b, err := json.Marshal(v)
		if err != nil {
			return
		}
		_, _ = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", name, b)
		flusher.Flush()
	}

	if s.waMgr == nil {
		sendEvent("wa", wa.ConnectionState{Status: "disconnected"})
	}
	keepalive := time.NewTicker(20 * time.Second)
	defer keepalive.Stop()

	for {
		select {
		case <-r.Context().Done():
			return
		case <-s.shutdownCh:
			return
		case st, ok := <-waCh:
			if ok {
				sendEvent("wa", st)
			}
		case snap, ok := <-qCh:
			if ok {
				sendEvent("queue", snap)
			}
		case <-keepalive.C:
			_, _ = fmt.Fprint(w, ": ping\n\n")
			flusher.Flush()
		}
	}
}

func (s *Server) handleShutdown(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	go func() {
		time.Sleep(100 * time.Millisecond)
		s.triggerShutdown()
	}()
}

func (s *Server) handleStatus(w http.ResponseWriter, r *http.Request) {
	waState := wa.ConnectionState{Status: "disconnected"}
	if s.waMgr != nil {
		waState = s.waMgr.State()
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"wa":       waState,
		"queue":    s.runner.Snapshot(),
		"data_dir": s.dataDir,
		"today":    time.Now().Format("2006-01-02"),
		"version":  version.Current,
	})
}

func (s *Server) handleUpdateCheck(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	checker := s.updateChecker
	s.mu.Unlock()
	if checker == nil {
		writeJSON(w, http.StatusOK, version.UpdateInfo{CurrentVersion: version.Normalize(version.Current)})
		return
	}
	writeJSON(w, http.StatusOK, checker.Check(r.Context()))
}

func (s *Server) handleWAConnect(w http.ResponseWriter, r *http.Request) {
	if s.waMgr == nil {
		writeError(w, http.StatusServiceUnavailable, "WhatsApp manager unavailable")
		return
	}
	if err := s.waMgr.Connect(r.Context()); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, s.waMgr.State())
}

func (s *Server) handleWADisconnect(w http.ResponseWriter, r *http.Request) {
	if s.waMgr != nil {
		s.waMgr.Disconnect()
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleWALogout(w http.ResponseWriter, r *http.Request) {
	if s.waMgr == nil {
		writeError(w, http.StatusServiceUnavailable, "WhatsApp manager unavailable")
		return
	}
	if err := s.waMgr.Logout(r.Context()); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, s.waMgr.State())
}

func (s *Server) handleWADirectory(w http.ResponseWriter, r *http.Request) {
	if s.waMgr == nil {
		writeError(w, http.StatusServiceUnavailable, "WhatsApp manager unavailable")
		return
	}
	entries, err := s.waMgr.SyncDirectory(r.Context())
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"entries": entries})
}

func (s *Server) handleWAAvatar(w http.ResponseWriter, r *http.Request) {
	jid := strings.TrimSpace(r.URL.Query().Get("jid"))
	if jid == "" {
		writeError(w, http.StatusBadRequest, "missing jid")
		return
	}
	if s.waMgr == nil {
		http.NotFound(w, r)
		return
	}
	data, mime, err := s.waMgr.GetProfilePicture(r.Context(), jid)
	if err != nil {
		w.Header().Set("Cache-Control", "private, max-age=300")
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", mime)
	w.Header().Set("Cache-Control", "private, max-age=3600")
	_, _ = w.Write(data)
}

func (s *Server) handleWATraceGet(w http.ResponseWriter, r *http.Request) {
	if s.waMgr == nil {
		writeJSON(w, http.StatusOK, map[string]any{
			"level":   "INFO",
			"entries": []wa.TraceEntry{},
		})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"level":   s.waMgr.TraceLevel(),
		"entries": nonNil(s.waMgr.TraceEntries()),
	})
}

func (s *Server) handleWATracePost(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Level  string `json:"level"`
		Action string `json:"action"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if s.waMgr == nil {
		writeJSON(w, http.StatusOK, map[string]any{
			"level":   "INFO",
			"entries": []wa.TraceEntry{},
		})
		return
	}
	if strings.EqualFold(strings.TrimSpace(body.Action), "clear") {
		s.waMgr.ClearTrace()
	}
	if strings.TrimSpace(body.Level) != "" {
		s.waMgr.SetTraceLevel(body.Level)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"level":   s.waMgr.TraceLevel(),
		"entries": nonNil(s.waMgr.TraceEntries()),
	})
}

func (s *Server) handleListsGet(w http.ResponseWriter, r *http.Request) {
	lists, err := s.store.ListLists(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"lists": nonNil(lists)})
}

func (s *Server) handleListsCreate(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Name        string `json:"name"`
		Description string `json:"description"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	created, err := s.store.CreateList(r.Context(), body.Name, body.Description)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, created)
}

func (s *Server) handleListsUpdate(w http.ResponseWriter, r *http.Request) {
	id, err := parseID(r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid list id")
		return
	}
	var body struct {
		Name        string `json:"name"`
		Description string `json:"description"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	updated, err := s.store.UpdateList(r.Context(), id, body.Name, body.Description)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			writeError(w, http.StatusNotFound, "list not found")
			return
		}
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, updated)
}

func (s *Server) handleListsDelete(w http.ResponseWriter, r *http.Request) {
	id, err := parseID(r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid list id")
		return
	}
	if err := s.store.DeleteList(r.Context(), id); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			writeError(w, http.StatusNotFound, "list not found")
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleMembersGet(w http.ResponseWriter, r *http.Request) {
	id, err := parseID(r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid list id")
		return
	}
	members, err := s.store.ListMembers(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"members": nonNil(members)})
}

func (s *Server) handleMembersUpsert(w http.ResponseWriter, r *http.Request) {
	id, err := parseID(r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid list id")
		return
	}
	var body struct {
		Members []db.Member `json:"members"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	for i := range body.Members {
		body.Members[i].JID = db.NormalizeJID(body.Members[i].JID)
		if !body.Members[i].Active && body.Members[i].ID == 0 {
			body.Members[i].Active = true
		}
	}
	n, err := s.store.UpsertMembers(r.Context(), id, body.Members)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	members, err := s.store.ListMembers(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"added": n, "members": nonNil(members)})
}

func (s *Server) handleMemberUpdate(w http.ResponseWriter, r *http.Request) {
	listID, err := parseID(r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid list id")
		return
	}
	memberID, err := parseID(r.PathValue("memberId"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid member id")
		return
	}
	var body struct {
		DisplayName string `json:"display_name"`
		Salutation  string `json:"salutation"`
		Active      *bool  `json:"active"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	active := true
	if body.Active != nil {
		active = *body.Active
	}
	m, err := s.store.UpdateMember(r.Context(), listID, memberID, body.DisplayName, body.Salutation, active)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			writeError(w, http.StatusNotFound, "member not found")
			return
		}
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, m)
}

func (s *Server) handleMemberDelete(w http.ResponseWriter, r *http.Request) {
	listID, err := parseID(r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid list id")
		return
	}
	memberID, err := parseID(r.PathValue("memberId"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid member id")
		return
	}
	if err := s.store.DeleteMember(r.Context(), listID, memberID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			writeError(w, http.StatusNotFound, "member not found")
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleImportCSV(w http.ResponseWriter, r *http.Request) {
	listID, err := parseID(r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid list id")
		return
	}
	var reader io.Reader
	if strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/form-data") {
		if err := r.ParseMultipartForm(4 << 20); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		f, _, err := r.FormFile("file")
		if err != nil {
			writeError(w, http.StatusBadRequest, "missing CSV file field")
			return
		}
		defer f.Close()
		reader = f
	} else {
		reader = io.LimitReader(r.Body, 4<<20)
	}
	n, err := s.store.ImportListCSV(r.Context(), listID, reader)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	members, _ := s.store.ListMembers(r.Context(), listID)
	writeJSON(w, http.StatusOK, map[string]any{"imported": n, "members": nonNil(members)})
}

func (s *Server) handleExportCSV(w http.ResponseWriter, r *http.Request) {
	listID, err := parseID(r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid list id")
		return
	}
	data, err := s.store.ExportListCSV(r.Context(), listID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="mywa-list-%d.csv"`, listID))
	_, _ = w.Write(data)
}

func (s *Server) handleTemplatesGet(w http.ResponseWriter, r *http.Request) {
	tpls, err := s.store.ListTemplates(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"templates": nonNil(tpls)})
}

func (s *Server) handleTemplatesSave(w http.ResponseWriter, r *http.Request) {
	var body struct {
		ID    int64  `json:"id"`
		Title string `json:"title"`
		Body  string `json:"body"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	t, err := s.store.SaveTemplate(r.Context(), body.ID, body.Title, body.Body)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, t)
}

func (s *Server) handleTemplatesDelete(w http.ResponseWriter, r *http.Request) {
	id, err := parseID(r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid template id")
		return
	}
	if err := s.store.DeleteTemplate(r.Context(), id); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			writeError(w, http.StatusNotFound, "template not found")
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleSettingsGet(w http.ResponseWriter, r *http.Request) {
	cfg, err := s.store.GetSettings(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	// Never return the raw API key to GET; return mask + has_gemini_api_key.
	cfg.GeminiAPIKey = ""
	writeJSON(w, http.StatusOK, cfg)
}

func (s *Server) handleSettingsSave(w http.ResponseWriter, r *http.Request) {
	var body struct {
		db.Settings
		ClearGeminiAPIKey bool `json:"clear_gemini_api_key"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := s.store.SaveSettings(r.Context(), body.Settings, body.ClearGeminiAPIKey); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	cfg, err := s.store.GetSettings(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	cfg.GeminiAPIKey = ""
	writeJSON(w, http.StatusOK, cfg)
}

func (s *Server) handleComposeStateGet(w http.ResponseWriter, r *http.Request) {
	st, err := s.store.GetComposeState(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if st.SelectedListIDs == nil {
		st.SelectedListIDs = []int64{}
	}
	if st.MediaFilename != "" {
		safe := filepath.Base(st.MediaFilename)
		if _, err := os.Stat(filepath.Join(s.mediaDir, safe)); err != nil {
			st.MediaFilename = ""
			st.MediaMime = ""
			st.MediaSource = ""
		} else {
			st.MediaFilename = safe
		}
	}
	writeJSON(w, http.StatusOK, st)
}

func (s *Server) handleComposeStateSave(w http.ResponseWriter, r *http.Request) {
	var st db.ComposeState
	if err := decodeJSON(r, &st); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if strings.TrimSpace(st.MediaFilename) != "" {
		st.MediaFilename = filepath.Base(strings.TrimSpace(st.MediaFilename))
	} else {
		st.MediaFilename = ""
		st.MediaMime = ""
		st.MediaSource = ""
	}
	if err := s.store.SaveComposeState(r.Context(), st); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	st.HasSaved = true
	if st.SelectedListIDs == nil {
		st.SelectedListIDs = []int64{}
	}
	writeJSON(w, http.StatusOK, st)
}

func (s *Server) handleAIToday(w http.ResponseWriter, r *http.Request) {
	if s.geminiCli == nil {
		writeJSON(w, http.StatusOK, map[string]any{"image": nil})
		return
	}
	res, err := s.geminiCli.GetToday(r.Context(), time.Now())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"image": res})
}

func (s *Server) handleAIGenerate(w http.ResponseWriter, r *http.Request) {
	if s.geminiCli == nil {
		writeError(w, http.StatusServiceUnavailable, "Gemini client unavailable")
		return
	}
	var body struct {
		Prompt string `json:"prompt"`
		Force  bool   `json:"force"`
	}
	if r.Body != nil {
		_ = decodeJSON(r, &body)
	}
	res, err := s.geminiCli.GetOrGenerateDaily(r.Context(), body.Prompt, body.Force, time.Now())
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"image": res})
}

func (s *Server) handleMediaUpload(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseMultipartForm(16 << 20); err != nil {
		writeError(w, http.StatusBadRequest, "failed to parse upload: "+err.Error())
		return
	}
	file, _, err := r.FormFile("image")
	if err != nil {
		writeError(w, http.StatusBadRequest, "missing 'image' form file")
		return
	}
	defer file.Close()

	data, err := io.ReadAll(io.LimitReader(file, 16<<20))
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if len(data) == 0 {
		writeError(w, http.StatusBadRequest, "empty image file")
		return
	}
	mime := http.DetectContentType(data)
	ext := ".png"
	switch mime {
	case "image/jpeg":
		ext = ".jpg"
	case "image/png":
		ext = ".png"
	case "image/webp":
		ext = ".webp"
	default:
		writeError(w, http.StatusBadRequest, "unsupported image format (use PNG, JPEG, or WebP): "+mime)
		return
	}

	if err := os.MkdirAll(s.mediaDir, 0o700); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	filename := fmt.Sprintf("upload-%d%s", time.Now().UnixNano(), ext)
	if err := os.WriteFile(filepath.Join(s.mediaDir, filename), data, 0o600); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"filename":  filename,
		"mime_type": mime,
		"size":      len(data),
	})
}

func (s *Server) handleMediaGet(w http.ResponseWriter, r *http.Request) {
	name := filepath.Base(r.PathValue("filename"))
	if name == "" || name == "." || name == ".." || strings.ContainsAny(name, `/\`) {
		writeError(w, http.StatusBadRequest, "invalid filename")
		return
	}
	fullPath := filepath.Join(s.mediaDir, name)
	data, err := os.ReadFile(fullPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			writeError(w, http.StatusNotFound, "media not found")
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	w.Header().Set("Content-Type", http.DetectContentType(data))
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(data)
}

type previewItem struct {
	JID           string `json:"jid"`
	DisplayName   string `json:"display_name"`
	Salutation    string `json:"salutation"`
	ResolvedName  string `json:"resolved_name"`
	IsGroup       bool   `json:"is_group"`
	ListID        int64  `json:"list_id"`
	RenderedText  string `json:"rendered_text"`
	SentToday     bool   `json:"sent_today"`
	Selected      bool   `json:"selected"`
}

func (s *Server) handleCampaignPreview(w http.ResponseWriter, r *http.Request) {
	var body struct {
		ListIDs []int64 `json:"list_ids"`
		Text    string  `json:"text"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if len(body.ListIDs) == 0 {
		writeError(w, http.StatusBadRequest, "select at least one list")
		return
	}

	members, err := s.store.ActiveMembersByLists(r.Context(), body.ListIDs)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	now := time.Now()
	sentToday, err := s.store.SentTodayJIDs(r.Context(), now.Format("2006-01-02"))
	if err != nil {
		sentToday = map[string]bool{}
	}

	items := make([]previewItem, 0, len(members))
	for _, m := range members {
		rec := template.Recipient{
			DisplayName: m.DisplayName,
			Salutation:  m.Salutation,
			IsGroup:     m.IsGroup,
		}
		already := sentToday[m.JID]
		items = append(items, previewItem{
			JID:          m.JID,
			DisplayName:  m.DisplayName,
			Salutation:   m.Salutation,
			ResolvedName: template.ResolveName(rec),
			IsGroup:      m.IsGroup,
			ListID:       m.ListID,
			RenderedText: template.Render(body.Text, rec, now),
			SentToday:    already,
			Selected:     !already,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (s *Server) handleCampaignStart(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Items         []scheduler.Item `json:"items"`
		MediaFilename string           `json:"media_filename"`
		Config        scheduler.Config `json:"config"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if len(body.Items) == 0 {
		writeError(w, http.StatusBadRequest, "no recipients selected")
		return
	}

	var imgBytes []byte
	var imgMime string
	if name := strings.TrimSpace(body.MediaFilename); name != "" {
		safe := filepath.Base(name)
		data, err := os.ReadFile(filepath.Join(s.mediaDir, safe))
		if err != nil {
			writeError(w, http.StatusBadRequest, "attached image file not found: "+safe)
			return
		}
		imgBytes = data
		imgMime = http.DetectContentType(data)
	} else {
		for _, it := range body.Items {
			if strings.TrimSpace(it.RenderedText) == "" {
				writeError(w, http.StatusBadRequest, "message text is required when no image is attached")
				return
			}
		}
	}

	snap, err := s.runner.Start(body.Items, imgBytes, imgMime, body.Config)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, snap)
}

func (s *Server) handleCampaignPause(w http.ResponseWriter, r *http.Request) {
	if err := s.runner.Pause(); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, s.runner.Snapshot())
}

func (s *Server) handleCampaignResume(w http.ResponseWriter, r *http.Request) {
	if err := s.runner.Resume(); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, s.runner.Snapshot())
}

func (s *Server) handleCampaignAbort(w http.ResponseWriter, r *http.Request) {
	if err := s.runner.Abort(); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, s.runner.Snapshot())
}

func (s *Server) handleCampaignRetry(w http.ResponseWriter, r *http.Request) {
	snap, err := s.runner.RetryFailed()
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, snap)
}

func (s *Server) handleHistory(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	dateKey := q.Get("date")
	status := q.Get("status")
	limit, _ := strconv.Atoi(q.Get("limit"))
	logs, err := s.store.ListSendLogs(r.Context(), dateKey, status, limit)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"logs": nonNil(logs)})
}

func decodeJSON(r *http.Request, dst any) error {
	defer r.Body.Close()
	dec := json.NewDecoder(io.LimitReader(r.Body, 4<<20))
	if err := dec.Decode(dst); err != nil {
		return err
	}
	return nil
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]any{"error": msg})
}

func parseID(raw string) (int64, error) {
	return strconv.ParseInt(strings.TrimSpace(raw), 10, 64)
}

func nonNil[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}
