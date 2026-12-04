package db

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

// Store wraps the application SQLite database (mywa.db).
type Store struct {
	sql *sql.DB
}

// List represents a named contact list (e.g., Friends, Work).
type List struct {
	ID          int64  `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	MemberCount int    `json:"member_count"`
	CreatedAt   string `json:"created_at"`
}

// Member represents a recipient in a list.
type Member struct {
	ID          int64  `json:"id"`
	ListID      int64  `json:"list_id"`
	JID         string `json:"jid"`
	DisplayName string `json:"display_name"`
	Salutation  string `json:"salutation"`
	IsGroup     bool   `json:"is_group"`
	Active      bool   `json:"active"`
}

// Template represents a saved greeting message template.
type Template struct {
	ID        int64  `json:"id"`
	Title     string `json:"title"`
	Body      string `json:"body"`
	UpdatedAt string `json:"updated_at"`
}

// AIImage represents a cached daily Gemini AI image.
type AIImage struct {
	DateKey   string `json:"date_key"`
	Prompt    string `json:"prompt"`
	Model     string `json:"model"`
	FilePath  string `json:"file_path"`
	MimeType  string `json:"mime_type"`
	CreatedAt string `json:"created_at"`
}

// SendLog records a single message send attempt.
type SendLog struct {
	ID           int64  `json:"id"`
	CampaignID   string `json:"campaign_id"`
	DateKey      string `json:"date_key"`
	ListID       *int64 `json:"list_id,omitempty"`
	JID          string `json:"jid"`
	DisplayName  string `json:"display_name"`
	RenderedText string `json:"rendered_text"`
	HasImage     bool   `json:"has_image"`
	Status       string `json:"status"`
	ErrorMsg     string `json:"error_msg"`
	CreatedAt    string `json:"created_at"`
}

// Settings holds application configuration stored in SQLite.
type Settings struct {
	MinDelaySec       int    `json:"min_delay_sec"`
	MaxDelaySec       int    `json:"max_delay_sec"`
	BatchSize         int    `json:"batch_size"`
	BatchPauseMinSec  int    `json:"batch_pause_min_sec"`
	BatchPauseMaxSec  int    `json:"batch_pause_max_sec"`
	SimulateTyping    bool   `json:"simulate_typing"`
	Shuffle           bool   `json:"shuffle"`
	GeminiAPIKey      string `json:"gemini_api_key,omitempty"`
	HasGeminiAPIKey   bool   `json:"has_gemini_api_key"`
	GeminiAPIKeyMask  string `json:"gemini_api_key_mask,omitempty"`
	GeminiModel       string `json:"gemini_model"`
	GeminiAspectRatio string `json:"gemini_aspect_ratio"`
	GeminiDailyPrompt string `json:"gemini_daily_prompt"`
}

// ComposePacing stores optional per-compose pacing overrides.
type ComposePacing struct {
	MinDelaySec      int  `json:"min_delay_sec"`
	MaxDelaySec      int  `json:"max_delay_sec"`
	BatchSize        int  `json:"batch_size"`
	BatchPauseMinSec int  `json:"batch_pause_min_sec"`
	BatchPauseMaxSec int  `json:"batch_pause_max_sec"`
	SimulateTyping   bool `json:"simulate_typing"`
	Shuffle          bool `json:"shuffle"`
}

// ComposeState stores the persisted Compose & Send tab state.
type ComposeState struct {
	HasSaved         bool           `json:"has_saved"`
	SelectedListIDs  []int64        `json:"selected_list_ids"`
	MediaFilename    string         `json:"media_filename"`
	MediaMime        string         `json:"media_mime"`
	MediaSource      string         `json:"media_source"`
	GreetingText     string         `json:"greeting_text"`
	AIPromptOverride string         `json:"ai_prompt_override"`
	TargetListsOpen  *bool          `json:"target_lists_open,omitempty"`
	GreetingImgOpen  *bool          `json:"greeting_image_open,omitempty"`
	Pacing           *ComposePacing `json:"pacing,omitempty"`
}

// DefaultSettings returns safe initial defaults for personal use.
func DefaultSettings() Settings {
	return Settings{
		MinDelaySec:       18,
		MaxDelaySec:       45,
		BatchSize:         10,
		BatchPauseMinSec:  120,
		BatchPauseMaxSec:  240,
		SimulateTyping:    true,
		Shuffle:           false,
		GeminiModel:       "gemini-3.1-flash-image",
		GeminiAspectRatio: "1:1",
		GeminiDailyPrompt: "A warm, cheerful, tasteful morning greeting card illustration for {{day}}, {{date}}, soft sunlit aesthetic, high quality digital art, no text.",
	}
}

// SQLiteDSN builds a modernc.org/sqlite DSN with required pragmas.
var sqliteURIReplacer = strings.NewReplacer(
	"%", "%25",
	"?", "%3F",
	"#", "%23",
)

// SQLiteDSN builds a modernc.org/sqlite file: URI safe across Windows backslashes and #, ?, % paths.
func SQLiteDSN(path string) string {
	slashed := strings.ReplaceAll(path, "\\", "/")
	escaped := sqliteURIReplacer.Replace(slashed)
	return fmt.Sprintf("file:%s?_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)", escaped)
}

// Open initializes or opens mywa.db and runs schema migrations.
func Open(path string) (*Store, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, fmt.Errorf("create db dir: %w", err)
	}
	sqlDB, err := sql.Open("sqlite", SQLiteDSN(path))
	if err != nil {
		return nil, fmt.Errorf("open sqlite: %w", err)
	}
	sqlDB.SetMaxOpenConns(1)

	s := &Store{sql: sqlDB}
	if err := s.migrate(); err != nil {
		_ = sqlDB.Close()
		return nil, err
	}
	return s, nil
}

// Close closes the underlying SQLite connection.
func (s *Store) Close() error {
	if s == nil || s.sql == nil {
		return nil
	}
	return s.sql.Close()
}

func (s *Store) migrate() error {
	const schema = `
CREATE TABLE IF NOT EXISTS settings (
	key TEXT PRIMARY KEY,
	value TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS lists (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	name TEXT NOT NULL UNIQUE,
	description TEXT NOT NULL DEFAULT '',
	created_at DATETIME DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE IF NOT EXISTS list_members (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	list_id INTEGER NOT NULL REFERENCES lists(id) ON DELETE CASCADE,
	jid TEXT NOT NULL,
	display_name TEXT NOT NULL,
	salutation TEXT NOT NULL DEFAULT '',
	is_group INTEGER NOT NULL DEFAULT 0,
	active INTEGER NOT NULL DEFAULT 1,
	UNIQUE(list_id, jid)
);

CREATE TABLE IF NOT EXISTS templates (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	title TEXT NOT NULL,
	body TEXT NOT NULL,
	updated_at DATETIME DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE IF NOT EXISTS ai_images (
	date_key TEXT PRIMARY KEY,
	prompt TEXT NOT NULL,
	model TEXT NOT NULL,
	file_path TEXT NOT NULL,
	mime_type TEXT NOT NULL,
	created_at DATETIME DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE IF NOT EXISTS send_logs (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	campaign_id TEXT NOT NULL,
	date_key TEXT NOT NULL,
	list_id INTEGER,
	jid TEXT NOT NULL,
	display_name TEXT NOT NULL,
	rendered_text TEXT NOT NULL,
	has_image INTEGER NOT NULL DEFAULT 0,
	status TEXT NOT NULL,
	error_msg TEXT NOT NULL DEFAULT '',
	created_at DATETIME DEFAULT CURRENT_TIMESTAMP
);

CREATE INDEX IF NOT EXISTS idx_send_logs_date ON send_logs(date_key, status);
CREATE INDEX IF NOT EXISTS idx_send_logs_created ON send_logs(id DESC);
`
	if _, err := s.sql.Exec(schema); err != nil {
		return fmt.Errorf("migrate schema: %w", err)
	}

	// Seed default Friends list and starter template only if empty.
	var listCount int
	if err := s.sql.QueryRow(`SELECT COUNT(*) FROM lists`).Scan(&listCount); err == nil && listCount == 0 {
		_, _ = s.sql.Exec(`INSERT INTO lists (name, description) VALUES ('Friends', 'Close friends daily greetings'), ('Work', 'Colleagues and work contacts')`)
	}
	var tplCount int
	if err := s.sql.QueryRow(`SELECT COUNT(*) FROM templates`).Scan(&tplCount); err == nil && tplCount == 0 {
		_, _ = s.sql.Exec(`INSERT INTO templates (title, body) VALUES (?, ?)`,
			"Warm Morning Greeting",
			"{Good morning|Happy {{day}}|Wishing you a great {{day}}} {{name}}! Hope you have a wonderful day ahead.")
	}
	return nil
}

// GetSettings loads settings merged with defaults.
func (s *Store) GetSettings(ctx context.Context) (Settings, error) {
	cfg := DefaultSettings()
	rows, err := s.sql.QueryContext(ctx, `SELECT key, value FROM settings`)
	if err != nil {
		return cfg, err
	}
	defer rows.Close()

	kv := make(map[string]string)
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			return cfg, err
		}
		kv[k] = v
	}
	if err := rows.Err(); err != nil {
		return cfg, err
	}

	parseInt := func(k string, def int) int {
		v, ok := kv[k]
		if !ok || strings.TrimSpace(v) == "" {
			return def
		}
		var n int
		if _, err := fmt.Sscanf(v, "%d", &n); err == nil {
			return n
		}
		return def
	}
	parseBool := func(k string, def bool) bool {
		v, ok := kv[k]
		if !ok {
			return def
		}
		return v == "1" || strings.EqualFold(v, "true")
	}

	cfg.MinDelaySec = maxInt(1, parseInt("min_delay_sec", cfg.MinDelaySec))
	cfg.MaxDelaySec = maxInt(cfg.MinDelaySec, parseInt("max_delay_sec", cfg.MaxDelaySec))
	cfg.BatchSize = maxInt(1, parseInt("batch_size", cfg.BatchSize))
	cfg.BatchPauseMinSec = maxInt(0, parseInt("batch_pause_min_sec", cfg.BatchPauseMinSec))
	cfg.BatchPauseMaxSec = maxInt(cfg.BatchPauseMinSec, parseInt("batch_pause_max_sec", cfg.BatchPauseMaxSec))
	cfg.SimulateTyping = parseBool("simulate_typing", cfg.SimulateTyping)
	cfg.Shuffle = parseBool("shuffle", cfg.Shuffle)

	if v := strings.TrimSpace(kv["gemini_api_key"]); v != "" {
		cfg.GeminiAPIKey = v
		cfg.HasGeminiAPIKey = true
		cfg.GeminiAPIKeyMask = maskKey(v)
	}
	if v := strings.TrimSpace(kv["gemini_model"]); v != "" {
		cfg.GeminiModel = v
	}
	if v := strings.TrimSpace(kv["gemini_aspect_ratio"]); v != "" {
		cfg.GeminiAspectRatio = v
	}
	if v, ok := kv["gemini_daily_prompt"]; ok && strings.TrimSpace(v) != "" {
		cfg.GeminiDailyPrompt = v
	}
	return cfg, nil
}

// SaveSettings persists settings. If keepExistingKey is true and in.GeminiAPIKey is empty,
// the existing stored key is preserved.
func (s *Store) SaveSettings(ctx context.Context, in Settings, clearAPIKey bool) error {
	if in.MinDelaySec < 1 {
		in.MinDelaySec = 1
	}
	if in.MaxDelaySec < in.MinDelaySec {
		in.MaxDelaySec = in.MinDelaySec
	}
	if in.BatchSize < 1 {
		in.BatchSize = 1
	}
	if in.BatchPauseMinSec < 0 {
		in.BatchPauseMinSec = 0
	}
	if in.BatchPauseMaxSec < in.BatchPauseMinSec {
		in.BatchPauseMaxSec = in.BatchPauseMinSec
	}
	if strings.TrimSpace(in.GeminiModel) == "" {
		in.GeminiModel = DefaultSettings().GeminiModel
	}
	if strings.TrimSpace(in.GeminiAspectRatio) == "" {
		in.GeminiAspectRatio = DefaultSettings().GeminiAspectRatio
	}
	if strings.TrimSpace(in.GeminiDailyPrompt) == "" {
		in.GeminiDailyPrompt = DefaultSettings().GeminiDailyPrompt
	}

	tx, err := s.sql.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	pairs := map[string]string{
		"min_delay_sec":       fmt.Sprintf("%d", in.MinDelaySec),
		"max_delay_sec":       fmt.Sprintf("%d", in.MaxDelaySec),
		"batch_size":          fmt.Sprintf("%d", in.BatchSize),
		"batch_pause_min_sec": fmt.Sprintf("%d", in.BatchPauseMinSec),
		"batch_pause_max_sec": fmt.Sprintf("%d", in.BatchPauseMaxSec),
		"simulate_typing":     boolStr(in.SimulateTyping),
		"shuffle":             boolStr(in.Shuffle),
		"gemini_model":        strings.TrimSpace(in.GeminiModel),
		"gemini_aspect_ratio": strings.TrimSpace(in.GeminiAspectRatio),
		"gemini_daily_prompt": strings.TrimSpace(in.GeminiDailyPrompt),
	}

	if clearAPIKey {
		if _, err := tx.ExecContext(ctx, `DELETE FROM settings WHERE key = 'gemini_api_key'`); err != nil {
			return err
		}
	} else if key := strings.TrimSpace(in.GeminiAPIKey); key != "" {
		pairs["gemini_api_key"] = key
	}

	for k, v := range pairs {
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO settings (key, value) VALUES (?, ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value`,
			k, v,
		); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// ListLists returns all contact lists with active member counts.
func (s *Store) ListLists(ctx context.Context) ([]List, error) {
	rows, err := s.sql.QueryContext(ctx, `
		SELECT l.id, l.name, l.description,
		       COUNT(CASE WHEN m.active = 1 THEN 1 END) AS member_count,
		       l.created_at
		FROM lists l
		LEFT JOIN list_members m ON m.list_id = l.id
		GROUP BY l.id
		ORDER BY l.name COLLATE NOCASE ASC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []List
	for rows.Next() {
		var item List
		if err := rows.Scan(&item.ID, &item.Name, &item.Description, &item.MemberCount, &item.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}


// CreateList creates a new contact list.
func (s *Store) CreateList(ctx context.Context, name, description string) (List, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return List{}, errors.New("list name is required")
	}
	res, err := s.sql.ExecContext(ctx, `INSERT INTO lists (name, description) VALUES (?, ?)`, name, strings.TrimSpace(description))
	if err != nil {
		return List{}, err
	}
	id, _ := res.LastInsertId()
	return s.GetList(ctx, id)
}

// GetList fetches a single list by ID.
func (s *Store) GetList(ctx context.Context, id int64) (List, error) {
	var item List
	err := s.sql.QueryRowContext(ctx, `
		SELECT l.id, l.name, l.description,
		       COUNT(CASE WHEN m.active = 1 THEN 1 END) AS member_count,
		       l.created_at
		FROM lists l
		LEFT JOIN list_members m ON m.list_id = l.id
		WHERE l.id = ?
		GROUP BY l.id
	`, id).Scan(&item.ID, &item.Name, &item.Description, &item.MemberCount, &item.CreatedAt)
	return item, err
}

// UpdateList updates list name and description.
func (s *Store) UpdateList(ctx context.Context, id int64, name, description string) (List, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return List{}, errors.New("list name is required")
	}
	res, err := s.sql.ExecContext(ctx, `UPDATE lists SET name = ?, description = ? WHERE id = ?`, name, strings.TrimSpace(description), id)
	if err != nil {
		return List{}, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return List{}, sql.ErrNoRows
	}
	return s.GetList(ctx, id)
}

// DeleteList removes a list and its members via cascade.
func (s *Store) DeleteList(ctx context.Context, id int64) error {
	res, err := s.sql.ExecContext(ctx, `DELETE FROM lists WHERE id = ?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

// ListMembers returns all members in a given list.
func (s *Store) ListMembers(ctx context.Context, listID int64) ([]Member, error) {
	rows, err := s.sql.QueryContext(ctx, `
		SELECT id, list_id, jid, display_name, salutation, is_group, active
		FROM list_members
		WHERE list_id = ?
		ORDER BY active DESC, display_name COLLATE NOCASE ASC
	`, listID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []Member
	for rows.Next() {
		var m Member
		var isGroup, active int
		if err := rows.Scan(&m.ID, &m.ListID, &m.JID, &m.DisplayName, &m.Salutation, &isGroup, &active); err != nil {
			return nil, err
		}
		m.IsGroup = isGroup == 1
		m.Active = active == 1
		out = append(out, m)
	}
	return out, rows.Err()
}


// UpsertMembers inserts or updates members in a list.
func (s *Store) UpsertMembers(ctx context.Context, listID int64, members []Member) (int, error) {
	if len(members) == 0 {
		return 0, nil
	}
	tx, err := s.sql.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()

	stmt, err := tx.PrepareContext(ctx, `
		INSERT INTO list_members (list_id, jid, display_name, salutation, is_group, active)
		VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT(list_id, jid) DO UPDATE SET
			display_name = excluded.display_name,
			salutation = CASE WHEN excluded.salutation <> '' THEN excluded.salutation ELSE list_members.salutation END,
			is_group = excluded.is_group,
			active = excluded.active
	`)
	if err != nil {
		return 0, err
	}
	defer stmt.Close()

	count := 0
	for _, m := range members {
		jid := strings.TrimSpace(m.JID)
		if jid == "" {
			continue
		}
		display := strings.TrimSpace(m.DisplayName)
		if display == "" {
			display = jid
		}
		isGroup := 0
		if m.IsGroup || strings.HasSuffix(jid, "@g.us") {
			isGroup = 1
		}
		active := 1
		if !m.Active {
			active = 0
		}
		if _, err := stmt.ExecContext(ctx, listID, jid, display, strings.TrimSpace(m.Salutation), isGroup, active); err != nil {
			return count, err
		}
		count++
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return count, nil
}

// UpdateMember edits a member's display name, salutation, and active flag.
func (s *Store) UpdateMember(ctx context.Context, listID, memberID int64, displayName, salutation string, active bool) (Member, error) {
	activeInt := 0
	if active {
		activeInt = 1
	}
	res, err := s.sql.ExecContext(ctx, `
		UPDATE list_members
		SET display_name = COALESCE(NULLIF(?, ''), display_name),
		    salutation = ?,
		    active = ?
		WHERE id = ? AND list_id = ?
	`, strings.TrimSpace(displayName), strings.TrimSpace(salutation), activeInt, memberID, listID)
	if err != nil {
		return Member{}, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return Member{}, sql.ErrNoRows
	}
	var m Member
	var isGroup, act int
	err = s.sql.QueryRowContext(ctx, `
		SELECT id, list_id, jid, display_name, salutation, is_group, active
		FROM list_members WHERE id = ? AND list_id = ?
	`, memberID, listID).Scan(&m.ID, &m.ListID, &m.JID, &m.DisplayName, &m.Salutation, &isGroup, &act)
	m.IsGroup = isGroup == 1
	m.Active = act == 1
	return m, err
}

// DeleteMember removes a member from a list.
func (s *Store) DeleteMember(ctx context.Context, listID, memberID int64) error {
	res, err := s.sql.ExecContext(ctx, `DELETE FROM list_members WHERE id = ? AND list_id = ?`, memberID, listID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

// ActiveMembersByLists returns deduplicated active members across the requested list IDs.
func (s *Store) ActiveMembersByLists(ctx context.Context, listIDs []int64) ([]Member, error) {
	if len(listIDs) == 0 {
		return nil, nil
	}
	placeholders := make([]string, len(listIDs))
	args := make([]any, len(listIDs))
	for i, id := range listIDs {
		placeholders[i] = "?"
		args[i] = id
	}
	query := fmt.Sprintf(`
		SELECT id, list_id, jid, display_name, salutation, is_group, active
		FROM list_members
		WHERE active = 1 AND list_id IN (%s)
		ORDER BY id ASC
	`, strings.Join(placeholders, ","))

	rows, err := s.sql.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	seen := make(map[string]bool)
	var out []Member
	for rows.Next() {
		var m Member
		var isGroup, active int
		if err := rows.Scan(&m.ID, &m.ListID, &m.JID, &m.DisplayName, &m.Salutation, &isGroup, &active); err != nil {
			return nil, err
		}
		if seen[m.JID] {
			continue
		}
		seen[m.JID] = true
		m.IsGroup = isGroup == 1
		m.Active = active == 1
		out = append(out, m)
	}
	return out, rows.Err()
}


// ExportListCSV exports a list's members as CSV bytes.
func (s *Store) ExportListCSV(ctx context.Context, listID int64) ([]byte, error) {
	members, err := s.ListMembers(ctx, listID)
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	w := csv.NewWriter(&buf)
	_ = w.Write([]string{"jid_or_phone", "display_name", "salutation", "is_group", "active"})
	for _, m := range members {
		_ = w.Write([]string{
			m.JID,
			m.DisplayName,
			m.Salutation,
			boolStr(m.IsGroup),
			boolStr(m.Active),
		})
	}
	w.Flush()
	return buf.Bytes(), w.Error()
}

// ImportListCSV parses CSV data (phone/jid, display_name, salutation, ...) and upserts into listID.
func (s *Store) ImportListCSV(ctx context.Context, listID int64, r io.Reader) (int, error) {
	cr := csv.NewReader(r)
	cr.FieldsPerRecord = -1
	cr.TrimLeadingSpace = true

	var members []Member
	rowIdx := 0
	for {
		rec, err := cr.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			return 0, fmt.Errorf("parse csv row %d: %w", rowIdx+1, err)
		}
		rowIdx++
		if len(rec) == 0 {
			continue
		}
		first := strings.TrimSpace(strings.TrimPrefix(rec[0], "\ufeff"))
		if first == "" {
			continue
		}
		lowerFirst := strings.ToLower(first)
		if rowIdx == 1 && (lowerFirst == "jid" || lowerFirst == "jid_or_phone" || lowerFirst == "phone" || lowerFirst == "number") {
			continue
		}
		jid := NormalizeJID(first)
		if jid == "" {
			continue
		}
		display := jid
		if len(rec) > 1 && strings.TrimSpace(rec[1]) != "" {
			display = strings.TrimSpace(rec[1])
		}
		sal := ""
		if len(rec) > 2 {
			sal = strings.TrimSpace(rec[2])
		}
		isGroup := strings.HasSuffix(jid, "@g.us")
		if len(rec) > 3 && strings.TrimSpace(rec[3]) != "" {
			v := strings.TrimSpace(rec[3])
			isGroup = v == "1" || strings.EqualFold(v, "true")
		}
		active := true
		if len(rec) > 4 && strings.TrimSpace(rec[4]) != "" {
			v := strings.TrimSpace(rec[4])
			active = v == "1" || strings.EqualFold(v, "true")
		}
		members = append(members, Member{
			JID:         jid,
			DisplayName: display,
			Salutation:  sal,
			IsGroup:     isGroup,
			Active:      active,
		})
	}
	return s.UpsertMembers(ctx, listID, members)
}

// NormalizeJID turns a raw phone number (e.g. "+91 98765-43210") or JID into a WhatsApp JID string.
func NormalizeJID(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if strings.Contains(raw, "@") {
		return raw
	}
	var digits strings.Builder
	for _, ch := range raw {
		if ch >= '0' && ch <= '9' {
			digits.WriteRune(ch)
		}
	}
	if digits.Len() == 0 {
		return ""
	}
	return digits.String() + "@s.whatsapp.net"
}

// ListTemplates returns all saved message templates.
func (s *Store) ListTemplates(ctx context.Context) ([]Template, error) {
	rows, err := s.sql.QueryContext(ctx, `SELECT id, title, body, updated_at FROM templates ORDER BY updated_at DESC, id DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []Template
	for rows.Next() {
		var t Template
		if err := rows.Scan(&t.ID, &t.Title, &t.Body, &t.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}


// SaveTemplate creates or updates a template.
func (s *Store) SaveTemplate(ctx context.Context, id int64, title, body string) (Template, error) {
	title = strings.TrimSpace(title)
	if title == "" {
		return Template{}, errors.New("template title is required")
	}
	if strings.TrimSpace(body) == "" {
		return Template{}, errors.New("template body is required")
	}
	if id > 0 {
		_, err := s.sql.ExecContext(ctx, `UPDATE templates SET title = ?, body = ?, updated_at = CURRENT_TIMESTAMP WHERE id = ?`, title, body, id)
		if err != nil {
			return Template{}, err
		}
	} else {
		res, err := s.sql.ExecContext(ctx, `INSERT INTO templates (title, body) VALUES (?, ?)`, title, body)
		if err != nil {
			return Template{}, err
		}
		id, _ = res.LastInsertId()
	}
	var t Template
	err := s.sql.QueryRowContext(ctx, `SELECT id, title, body, updated_at FROM templates WHERE id = ?`, id).
		Scan(&t.ID, &t.Title, &t.Body, &t.UpdatedAt)
	return t, err
}

// DeleteTemplate deletes a saved template.
func (s *Store) DeleteTemplate(ctx context.Context, id int64) error {
	res, err := s.sql.ExecContext(ctx, `DELETE FROM templates WHERE id = ?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

// GetAIImage returns the cached daily AI image for dateKey (YYYY-MM-DD).
func (s *Store) GetAIImage(ctx context.Context, dateKey string) (AIImage, error) {
	var img AIImage
	err := s.sql.QueryRowContext(ctx, `
		SELECT date_key, prompt, model, file_path, mime_type, created_at
		FROM ai_images WHERE date_key = ?
	`, dateKey).Scan(&img.DateKey, &img.Prompt, &img.Model, &img.FilePath, &img.MimeType, &img.CreatedAt)
	return img, err
}

// UpsertAIImage stores or replaces the cached daily AI image record.
func (s *Store) UpsertAIImage(ctx context.Context, img AIImage) error {
	_, err := s.sql.ExecContext(ctx, `
		INSERT INTO ai_images (date_key, prompt, model, file_path, mime_type, created_at)
		VALUES (?, ?, ?, ?, ?, CURRENT_TIMESTAMP)
		ON CONFLICT(date_key) DO UPDATE SET
			prompt = excluded.prompt,
			model = excluded.model,
			file_path = excluded.file_path,
			mime_type = excluded.mime_type,
			created_at = CURRENT_TIMESTAMP
	`, img.DateKey, img.Prompt, img.Model, img.FilePath, img.MimeType)
	return err
}

// AddSendLog inserts a send attempt record.
func (s *Store) AddSendLog(ctx context.Context, entry SendLog) error {
	hasImg := 0
	if entry.HasImage {
		hasImg = 1
	}
	if entry.DateKey == "" {
		entry.DateKey = time.Now().Format("2006-01-02")
	}
	_, err := s.sql.ExecContext(ctx, `
		INSERT INTO send_logs (campaign_id, date_key, list_id, jid, display_name, rendered_text, has_image, status, error_msg)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, entry.CampaignID, entry.DateKey, entry.ListID, entry.JID, entry.DisplayName, entry.RenderedText, hasImg, entry.Status, entry.ErrorMsg)
	return err
}

// SentTodayJIDs returns a set of JIDs that already have status='sent' for dateKey.
func (s *Store) SentTodayJIDs(ctx context.Context, dateKey string) (map[string]bool, error) {
	rows, err := s.sql.QueryContext(ctx, `
		SELECT DISTINCT jid FROM send_logs WHERE date_key = ? AND status = 'sent'
	`, dateKey)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make(map[string]bool)
	for rows.Next() {
		var jid string
		if err := rows.Scan(&jid); err != nil {
			return nil, err
		}
		out[jid] = true
	}
	return out, rows.Err()
}


// ListSendLogs returns recent send logs with optional status/date filtering.
func (s *Store) ListSendLogs(ctx context.Context, dateKey, status string, limit int) ([]SendLog, error) {
	if limit <= 0 || limit > 500 {
		limit = 200
	}
	var conds []string
	var args []any
	if strings.TrimSpace(dateKey) != "" {
		conds = append(conds, "date_key = ?")
		args = append(args, strings.TrimSpace(dateKey))
	}
	if strings.TrimSpace(status) != "" {
		conds = append(conds, "status = ?")
		args = append(args, strings.TrimSpace(status))
	}
	where := ""
	if len(conds) > 0 {
		where = "WHERE " + strings.Join(conds, " AND ")
	}
	args = append(args, limit)
	query := fmt.Sprintf(`
		SELECT id, campaign_id, date_key, list_id, jid, display_name, rendered_text, has_image, status, error_msg, created_at
		FROM send_logs
		%s
		ORDER BY id DESC
		LIMIT ?
	`, where)

	rows, err := s.sql.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []SendLog
	for rows.Next() {
		var l SendLog
		var listID sql.NullInt64
		var hasImg int
		if err := rows.Scan(&l.ID, &l.CampaignID, &l.DateKey, &listID, &l.JID, &l.DisplayName, &l.RenderedText, &hasImg, &l.Status, &l.ErrorMsg, &l.CreatedAt); err != nil {
			return nil, err
		}
		if listID.Valid {
			v := listID.Int64
			l.ListID = &v
		}
		l.HasImage = hasImg == 1
		l.CreatedAt = normalizeTimestampUTC(l.CreatedAt)
		out = append(out, l)
	}
	return out, rows.Err()
}


// GetComposeState loads the persisted Compose tab state from the settings table.
func (s *Store) GetComposeState(ctx context.Context) (ComposeState, error) {
	var raw string
	err := s.sql.QueryRowContext(ctx, `SELECT value FROM settings WHERE key = 'compose_state'`).Scan(&raw)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ComposeState{SelectedListIDs: []int64{}}, nil
		}
		return ComposeState{}, err
	}
	var st ComposeState
	if err := json.Unmarshal([]byte(raw), &st); err != nil {
		return ComposeState{SelectedListIDs: []int64{}}, nil
	}
	if st.SelectedListIDs == nil {
		st.SelectedListIDs = []int64{}
	}
	st.HasSaved = true
	return st, nil
}

// SaveComposeState persists the Compose tab state to the settings table.
func (s *Store) SaveComposeState(ctx context.Context, st ComposeState) error {
	st.HasSaved = true
	if st.SelectedListIDs == nil {
		st.SelectedListIDs = []int64{}
	}
	raw, err := json.Marshal(st)
	if err != nil {
		return err
	}
	_, err = s.sql.ExecContext(ctx,
		`INSERT INTO settings (key, value) VALUES ('compose_state', ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value`,
		string(raw),
	)
	return err
}

func normalizeTimestampUTC(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
		return t.UTC().Format(time.RFC3339)
	}
	for _, layout := range []string{"2006-01-02 15:04:05", "2006-01-02 15:04:05.999999999", "2006-01-02T15:04:05"} {
		if t, err := time.ParseInLocation(layout, s, time.UTC); err == nil {
			return t.UTC().Format(time.RFC3339)
		}
	}
	return raw
}

func maskKey(k string) string {
	if len(k) <= 8 {
		return "****"
	}
	return k[:4] + "..." + k[len(k)-4:]
}

func boolStr(b bool) string {
	if b {
		return "1"
	}
	return "0"
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
