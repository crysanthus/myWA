package wa

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	_ "image/png"
	"io"
	"math/rand/v2"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/skip2/go-qrcode"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waCompanionReg"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/store/sqlstore"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	waLog "go.mau.fi/whatsmeow/util/log"
	"golang.org/x/image/draw"
	_ "golang.org/x/image/webp"
	"google.golang.org/protobuf/proto"

	"mywa/internal/db"
)

func init() {
	store.DeviceProps.Os = proto.String("myWA")
	store.DeviceProps.PlatformType = waCompanionReg.DeviceProps_CHROME.Enum()
}

// Sender defines the minimal send capability needed by the campaign scheduler.
type Sender interface {
	SendGreeting(ctx context.Context, jidStr, text string, imageBytes []byte, imageMime string, simulateTyping bool) error
}

// ConnectionState represents the current WhatsApp session status.
type ConnectionState struct {
	Status     string `json:"status"` // disconnected | qr | connecting | connected
	AccountJID string `json:"account_jid,omitempty"`
	PushName   string `json:"push_name,omitempty"`
	QRBase64   string `json:"qr_base64,omitempty"`
	Message    string `json:"message,omitempty"`
}

// DirectoryEntry represents a synced WhatsApp contact or group.
type DirectoryEntry struct {
	JID           string `json:"jid"`
	DisplayName   string `json:"display_name"`
	SuggestedName string `json:"suggested_name"`
	Phone         string `json:"phone,omitempty"`
	IsGroup       bool   `json:"is_group"`
}

// ErrNoAvatar indicates the contact/group has no accessible profile photo.
var ErrNoAvatar = errors.New("no profile picture available")

// Manager owns the whatsmeow client and session.db container.
type Manager struct {
	sessionDBPath string
	avatarsDir    string
	trace         *TraceBuffer
	mu            sync.RWMutex
	container     *sqlstore.Container
	client        *whatsmeow.Client
	state         ConnectionState
	presenceSent  bool
	listeners     map[chan ConnectionState]struct{}
	qrCancel      context.CancelFunc

	avatarSem  chan struct{}
	avatarMu   sync.Mutex
	noAvatar   map[string]time.Time
	avatarHTTP *http.Client
}

// NewManager opens session.db and prepares the whatsmeow client.
func NewManager(sessionDBPath string) (*Manager, error) {
	if err := os.MkdirAll(filepath.Dir(sessionDBPath), 0o700); err != nil {
		return nil, fmt.Errorf("create session dir: %w", err)
	}
	m := &Manager{
		sessionDBPath: sessionDBPath,
		avatarsDir:    filepath.Join(filepath.Dir(sessionDBPath), "avatars"),
		trace:         NewTraceBuffer("INFO", false),
		state:         ConnectionState{Status: "disconnected"},
		listeners:     make(map[chan ConnectionState]struct{}),
		avatarSem:     make(chan struct{}, 3),
		noAvatar:      make(map[string]time.Time),
		avatarHTTP:    &http.Client{Timeout: 10 * time.Second},
	}
	if err := m.initClient(context.Background()); err != nil {
		return nil, err
	}
	return m, nil
}

// SetTraceLevel sets the whatsmeow protocol trace capture level ("DEBUG", "INFO", "WARN", "ERROR").
func (m *Manager) SetTraceLevel(level string, echoStdout ...bool) string {
	if m.trace == nil {
		return "INFO"
	}
	return m.trace.SetLevel(level, echoStdout...)
}

// TraceLevel returns the active whatsmeow trace capture level.
func (m *Manager) TraceLevel() string {
	if m.trace == nil {
		return "INFO"
	}
	return m.trace.Level()
}

// TraceEntries returns captured whatsmeow protocol log entries.
func (m *Manager) TraceEntries() []TraceEntry {
	if m.trace == nil {
		return []TraceEntry{}
	}
	return m.trace.Entries()
}

// ClearTrace clears captured whatsmeow protocol log entries.
func (m *Manager) ClearTrace() {
	if m.trace != nil {
		m.trace.Clear()
	}
}

func (m *Manager) traceAdd(level, module, format string, args ...any) {
	if m.trace == nil {
		return
	}
	m.trace.Add(level, module, fmt.Sprintf(format, args...))
}

func (m *Manager) traceLogger(module string) waLog.Logger {
	if m.trace == nil {
		return waLog.Noop
	}
	return m.trace.Logger(module)
}

func (m *Manager) initClient(ctx context.Context) error {
	dbLog := m.traceLogger("WA-DB")
	container, err := sqlstore.New(ctx, "sqlite", db.SQLiteDSN(m.sessionDBPath), dbLog)
	if err != nil {
		return fmt.Errorf("open session.db: %w", err)
	}
	deviceStore, err := container.GetFirstDevice(ctx)
	if err != nil {
		_ = container.Close()
		return fmt.Errorf("get first device: %w", err)
	}

	clientLog := m.traceLogger("WA")
	cli := whatsmeow.NewClient(deviceStore, clientLog)
	cli.SendReportingTokens = true
	cli.UseRetryMessageStore = true
	cli.UnifiedSessionInterval = 30 * time.Minute
	cli.AddEventHandler(m.handleEvent)

	m.mu.Lock()
	if m.container != nil {
		_ = m.container.Close()
	}
	m.container = container
	m.client = cli
	m.presenceSent = false
	m.mu.Unlock()
	return nil
}

// Subscribe registers a listener for connection state changes.
func (m *Manager) Subscribe() (<-chan ConnectionState, func()) {
	ch := make(chan ConnectionState, 8)
	m.mu.Lock()
	m.listeners[ch] = struct{}{}
	cur := m.state
	m.mu.Unlock()

	ch <- cur
	unsub := func() {
		m.mu.Lock()
		delete(m.listeners, ch)
		close(ch)
		m.mu.Unlock()
	}
	return ch, unsub
}

// State returns a snapshot of the current connection state.
func (m *Manager) State() ConnectionState {
	m.mu.RLock()
	defer m.mu.RUnlock()
	s := m.state
	if s.Status == "connected" && s.PushName == "" && m.client != nil && m.client.Store != nil && m.client.Store.PushName != "" {
		s.PushName = m.client.Store.PushName
	}
	return s
}

func (m *Manager) setState(s ConnectionState) {
	m.mu.Lock()
	m.state = s
	for ch := range m.listeners {
		select {
		case ch <- s:
		default:
		}
	}
	m.mu.Unlock()
}

func (m *Manager) announcePresence(cli *whatsmeow.Client) {
	if cli == nil || !cli.IsConnected() || cli.Store == nil || cli.Store.PushName == "" {
		return
	}
	m.mu.Lock()
	if m.presenceSent {
		m.mu.Unlock()
		return
	}
	m.presenceSent = true
	m.mu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := cli.SendPresence(ctx, types.PresenceAvailable); err != nil {
		m.mu.Lock()
		m.presenceSent = false
		m.mu.Unlock()
		m.traceAdd("WARN", "myWA/Presence", "SendPresence(available) failed: %v", err)
		return
	}
	m.traceAdd("INFO", "myWA/Presence", "Sent PresenceAvailable (pushName=%q)", cli.Store.PushName)
}

func (m *Manager) handleEvent(rawEvt any) {
	switch evt := rawEvt.(type) {
	case *events.PairSuccess:
		m.traceAdd("INFO", "myWA/Event", "PairSuccess id=%s lid=%s platform=%s", evt.ID, evt.LID, evt.Platform)
		m.setState(ConnectionState{
			Status:  "connecting",
			Message: "Paired! Finishing connection...",
		})
	case *events.Connected:
		m.mu.Lock()
		cli := m.client
		m.presenceSent = false
		m.mu.Unlock()
		var jidStr, lidStr, push string
		if cli != nil && cli.Store != nil {
			if cli.Store.ID != nil {
				jidStr = cli.Store.ID.ToNonAD().String()
			}
			if !cli.Store.LID.IsEmpty() {
				lidStr = cli.Store.LID.String()
			}
			push = cli.Store.PushName
		}
		m.traceAdd("INFO", "myWA/Event", "Connected jid=%s lid=%s pushName=%q", jidStr, lidStr, push)
		m.setState(ConnectionState{
			Status:     "connected",
			AccountJID: jidStr,
			PushName:   push,
			Message:    "Connected to WhatsApp",
		})
		if cli != nil && push != "" {
			go m.announcePresence(cli)
		}
	case *events.PushNameSetting:
		cur := m.State()
		if cur.Status == "connected" {
			name := evt.Action.GetName()
			m.mu.RLock()
			cli := m.client
			needPresence := !m.presenceSent
			if name == "" && cli != nil && cli.Store != nil {
				name = cli.Store.PushName
			}
			m.mu.RUnlock()
			if name != "" {
				cur.PushName = name
				m.setState(cur)
				if needPresence && cli != nil {
					go m.announcePresence(cli)
				}
			}
		}
	case *events.Disconnected:
		m.mu.Lock()
		m.presenceSent = false
		m.mu.Unlock()
		m.traceAdd("INFO", "myWA/Event", "Disconnected from WhatsApp")
		cur := m.State()
		if cur.Status == "connected" {
			m.setState(ConnectionState{
				Status:     "disconnected",
				AccountJID: cur.AccountJID,
				PushName:   cur.PushName,
				Message:    "Disconnected from WhatsApp",
			})
		}
	case *events.LoggedOut:
		desc := evt.PermanentDisconnectDescription()
		m.traceAdd("WARN", "myWA/Event", "LoggedOut reason=%v desc=%s", evt.Reason, desc)
		m.setState(ConnectionState{
			Status:  "disconnected",
			Message: fmt.Sprintf("Logged out: %s", desc),
		})
	case *events.Receipt:
		switch evt.Type {
		case types.ReceiptTypeDelivered:
			m.traceAdd("INFO", "myWA/Event", "DELIVERED (2 ticks) chat=%s sender=%s ids=%v", evt.Chat, evt.Sender, evt.MessageIDs)
		case types.ReceiptTypeRead, types.ReceiptTypeReadSelf:
			m.traceAdd("INFO", "myWA/Event", "READ (%s) chat=%s sender=%s ids=%v", evt.Type, evt.Chat, evt.Sender, evt.MessageIDs)
		case types.ReceiptTypePlayed, types.ReceiptTypePlayedSelf:
			m.traceAdd("INFO", "myWA/Event", "PLAYED (%s) chat=%s sender=%s ids=%v", evt.Type, evt.Chat, evt.Sender, evt.MessageIDs)
		case types.ReceiptTypeRetry:
			m.traceAdd("WARN", "myWA/Event", "RETRY REQUESTED (recipient failed to decrypt) chat=%s sender=%s ids=%v", evt.Chat, evt.Sender, evt.MessageIDs)
		case types.ReceiptTypeServerError:
			m.traceAdd("ERROR", "myWA/Event", "SERVER ERROR RECEIPT chat=%s sender=%s ids=%v", evt.Chat, evt.Sender, evt.MessageIDs)
		default:
			m.traceAdd("INFO", "myWA/Event", "RECEIPT (%s) chat=%s sender=%s ids=%v", evt.Type, evt.Chat, evt.Sender, evt.MessageIDs)
		}
	case *events.StreamError:
		m.traceAdd("ERROR", "myWA/Event", "StreamError code=%s raw=%s", evt.Code, evt.Raw)
	case *events.ConnectFailure:
		m.traceAdd("ERROR", "myWA/Event", "ConnectFailure reason=%d message=%q", evt.Reason, evt.Message)
	case *events.TemporaryBan:
		m.traceAdd("ERROR", "myWA/Event", "TemporaryBan code=%v expire=%s", evt.Code, evt.Expire)
	case *events.UndecryptableMessage:
		m.traceAdd("WARN", "myWA/Event", "UndecryptableMessage chat=%s sender=%s id=%s type=%s", evt.Info.Chat, evt.Info.Sender, evt.Info.ID, evt.UnavailableType)
	case *events.OfflineSyncCompleted:
		m.traceAdd("INFO", "myWA/Event", "OfflineSyncCompleted count=%d", evt.Count)
	}
}

// AutoConnectIfPaired connects automatically at startup if a paired device exists in session.db.
func (m *Manager) AutoConnectIfPaired(ctx context.Context) {
	m.mu.RLock()
	cli := m.client
	m.mu.RUnlock()
	if cli == nil || cli.Store == nil || cli.Store.ID == nil {
		return
	}
	go func() {
		_ = m.Connect(ctx)
	}()
}

// Connect initiates a WhatsApp session, emitting QR codes if not yet paired.
func (m *Manager) Connect(ctx context.Context) error {
	m.mu.Lock()
	cli := m.client
	if cli == nil {
		m.mu.Unlock()
		return errors.New("whatsapp client not initialized")
	}
	if cli.IsConnected() {
		m.mu.Unlock()
		return nil
	}
	if m.qrCancel != nil {
		m.qrCancel()
		m.qrCancel = nil
	}
	paired := cli.Store != nil && cli.Store.ID != nil
	m.mu.Unlock()

	if paired {
		m.setState(ConnectionState{
			Status:  "connecting",
			Message: "Connecting saved WhatsApp session...",
		})
		if err := cli.Connect(); err != nil {
			m.setState(ConnectionState{Status: "disconnected", Message: err.Error()})
			return err
		}
		return nil
	}

	qrCtx, cancel := context.WithCancel(context.Background())
	m.mu.Lock()
	m.qrCancel = cancel
	m.mu.Unlock()

	qrChan, err := cli.GetQRChannel(qrCtx)
	if err != nil {
		cancel()
		m.setState(ConnectionState{Status: "disconnected", Message: err.Error()})
		return err
	}
	m.setState(ConnectionState{Status: "connecting", Message: "Requesting QR code..."})
	if err := cli.Connect(); err != nil {
		cancel()
		m.setState(ConnectionState{Status: "disconnected", Message: err.Error()})
		return err
	}

	go func() {
		defer cancel()
		for evt := range qrChan {
			switch evt.Event {
			case "code":
				pngBytes, err := qrcode.Encode(evt.Code, qrcode.Medium, 280)
				if err != nil {
					continue
				}
				m.setState(ConnectionState{
					Status:   "qr",
					QRBase64: "data:image/png;base64," + base64.StdEncoding.EncodeToString(pngBytes),
					Message:  "Scan this QR code with WhatsApp → Linked Devices",
				})
			case "success":
				m.setState(ConnectionState{Status: "connecting", Message: "QR scanned! Completing link..."})
			case "timeout":
				m.setState(ConnectionState{Status: "disconnected", Message: "QR code timed out. Click Connect to try again."})
			case "error":
				msg := "Pairing error"
				if evt.Error != nil {
					msg = evt.Error.Error()
				}
				m.setState(ConnectionState{Status: "disconnected", Message: msg})
			}
		}
	}()
	return nil
}

// Disconnect closes the active websocket without unlinking the device.
func (m *Manager) Disconnect() {
	m.mu.Lock()
	if m.qrCancel != nil {
		m.qrCancel()
		m.qrCancel = nil
	}
	cli := m.client
	m.mu.Unlock()

	if cli != nil {
		cli.Disconnect()
	}
	m.setState(ConnectionState{Status: "disconnected", Message: "Disconnected"})
}

// Logout unlinks the WhatsApp device and resets session.db cleanly.
func (m *Manager) Logout(ctx context.Context) error {
	m.mu.Lock()
	if m.qrCancel != nil {
		m.qrCancel()
		m.qrCancel = nil
	}
	cli := m.client
	m.mu.Unlock()

	if cli != nil {
		if cli.IsConnected() && cli.Store != nil && cli.Store.ID != nil {
			if err := cli.Logout(ctx); err != nil {
				cli.Disconnect()
				_ = cli.Store.Delete(ctx)
			}
		} else {
			cli.Disconnect()
			if cli.Store != nil {
				_ = cli.Store.Delete(ctx)
			}
		}
	}
	if err := m.initClient(ctx); err != nil {
		return err
	}
	m.setState(ConnectionState{Status: "disconnected", Message: "Device unlinked"})
	return nil
}

// Close disconnects and closes session.db on shutdown.
func (m *Manager) Close() {
	m.Disconnect()
	m.mu.Lock()
	if m.container != nil {
		_ = m.container.Close()
		m.container = nil
	}
	m.mu.Unlock()
}

// SyncDirectory fetches synced WhatsApp contacts and joined groups.
func (m *Manager) SyncDirectory(ctx context.Context) ([]DirectoryEntry, error) {
	m.mu.RLock()
	cli := m.client
	m.mu.RUnlock()
	if cli == nil || !cli.IsConnected() {
		return nil, errors.New("WhatsApp is not connected")
	}

	var entries []DirectoryEntry

	contacts, err := cli.Store.Contacts.GetAllContacts(ctx)
	if err == nil {
		for jid, info := range contacts {
			if jid.Server != types.DefaultUserServer {
				continue
			}
			display := firstNonEmpty(info.FullName, info.FirstName, info.BusinessName, info.PushName, "+"+jid.User)
			suggested := firstNonEmpty(info.FirstName, firstWord(info.FullName), firstWord(info.PushName), display)
			entries = append(entries, DirectoryEntry{
				JID:           jid.ToNonAD().String(),
				DisplayName:   display,
				SuggestedName: suggested,
				Phone:         "+" + jid.User,
				IsGroup:       false,
			})
		}
	}

	groups, err := cli.GetJoinedGroups(ctx)
	if err == nil {
		for _, g := range groups {
			if g == nil {
				continue
			}
			name := strings.TrimSpace(g.Name)
			if name == "" {
				name = g.JID.String()
			}
			entries = append(entries, DirectoryEntry{
				JID:           g.JID.String(),
				DisplayName:   name,
				SuggestedName: "everyone",
				IsGroup:       true,
			})
		}
	}

	sort.Slice(entries, func(i, j int) bool {
		if entries[i].IsGroup != entries[j].IsGroup {
			return !entries[i].IsGroup
		}
		return strings.ToLower(entries[i].DisplayName) < strings.ToLower(entries[j].DisplayName)
	})
	return entries, nil
}

// GetProfilePicture returns cached or freshly fetched preview profile photo bytes for jidStr.
func (m *Manager) GetProfilePicture(ctx context.Context, jidStr string) ([]byte, string, error) {
	jid, err := types.ParseJID(strings.TrimSpace(jidStr))
	if err != nil {
		return nil, "", fmt.Errorf("invalid JID %q: %w", jidStr, err)
	}
	normJID := jid.ToNonAD()
	key := normJID.String()
	cachePath := filepath.Join(m.avatarsDir, sanitizeAvatarName(key)+".jpg")

	if info, err := os.Stat(cachePath); err == nil && time.Since(info.ModTime()) < 24*time.Hour {
		if data, err := os.ReadFile(cachePath); err == nil && len(data) > 0 {
			return data, http.DetectContentType(data), nil
		}
	}

	m.avatarMu.Lock()
	negAt, hasNeg := m.noAvatar[key]
	m.avatarMu.Unlock()
	if hasNeg && time.Since(negAt) < 6*time.Hour {
		return nil, "", ErrNoAvatar
	}

	m.mu.RLock()
	cli := m.client
	m.mu.RUnlock()
	if cli == nil || !cli.IsConnected() {
		return nil, "", ErrNoAvatar
	}

	select {
	case m.avatarSem <- struct{}{}:
		defer func() { <-m.avatarSem }()
	case <-ctx.Done():
		return nil, "", ctx.Err()
	}

	picInfo, err := cli.GetProfilePictureInfo(ctx, normJID, &whatsmeow.GetProfilePictureParams{Preview: true})
	if err != nil || picInfo == nil || strings.TrimSpace(picInfo.URL) == "" {
		m.avatarMu.Lock()
		m.noAvatar[key] = time.Now()
		m.avatarMu.Unlock()
		return nil, "", ErrNoAvatar
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, picInfo.URL, nil)
	if err != nil {
		return nil, "", err
	}
	resp, err := m.avatarHTTP.Do(req)
	if err != nil {
		return nil, "", ErrNoAvatar
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, "", ErrNoAvatar
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil || len(data) == 0 {
		return nil, "", ErrNoAvatar
	}

	if err := os.MkdirAll(m.avatarsDir, 0o700); err == nil {
		_ = os.WriteFile(cachePath, data, 0o600)
	}
	return data, http.DetectContentType(data), nil
}

func sanitizeAvatarName(jid string) string {
	var b strings.Builder
	for _, r := range jid {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_':
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
	}
	return b.String()
}

// SendGreeting optionally simulates typing and sends a text or image+caption message.
func (m *Manager) SendGreeting(ctx context.Context, jidStr, text string, imageBytes []byte, imageMime string, simulateTyping bool) error {
	m.mu.RLock()
	cli := m.client
	m.mu.RUnlock()
	if cli == nil || !cli.IsConnected() {
		return errors.New("WhatsApp is not connected")
	}

	recipient, err := types.ParseJID(strings.TrimSpace(jidStr))
	if err != nil {
		return fmt.Errorf("invalid JID %q: %w", jidStr, err)
	}

	if simulateTyping {
		_ = cli.SendChatPresence(ctx, recipient, types.ChatPresenceComposing, types.ChatPresenceMediaText)
		typingWait := time.Duration(2000+rand.IntN(3000)) * time.Millisecond
		select {
		case <-ctx.Done():
			_ = cli.SendChatPresence(context.Background(), recipient, types.ChatPresencePaused, types.ChatPresenceMediaText)
			return ctx.Err()
		case <-time.After(typingWait):
		}
		_ = cli.SendChatPresence(ctx, recipient, types.ChatPresencePaused, types.ChatPresenceMediaText)
	}

	if len(imageBytes) == 0 {
		resp, err := cli.SendMessage(ctx, recipient, &waE2E.Message{
			Conversation: proto.String(text),
		})
		if err != nil {
			m.traceAdd("WARN", "myWA/Send", "Text SendMessage to=%s failed: %v", recipient, err)
			return err
		}
		m.traceAdd("INFO", "myWA/Send", "Text SENT (1 tick server ack) id=%s to=%s chat=%s ts=%s timings=%+v",
			resp.ID, recipient, resp.Chat, resp.Timestamp.Format(time.RFC3339), resp.DebugTimings)
		return nil
	}

	origMime := strings.TrimSpace(imageMime)
	if origMime == "" {
		origMime = http.DetectContentType(imageBytes)
	}
	imgBytes, mime, thumb, width, height, converted := prepareImageForWhatsApp(imageBytes, origMime)
	m.traceAdd("INFO", "myWA/Send", "Prepared image for to=%s origMime=%s outMime=%s converted=%v origBytes=%d outBytes=%d dims=%dx%d thumbBytes=%d",
		recipient, origMime, mime, converted, len(imageBytes), len(imgBytes), width, height, len(thumb))

	uploaded, err := cli.Upload(ctx, imgBytes, whatsmeow.MediaImage)
	if err != nil {
		m.traceAdd("WARN", "myWA/Send", "Upload failed for to=%s: %v", recipient, err)
		return fmt.Errorf("upload image: %w", err)
	}

	imgMsg := &waE2E.ImageMessage{
		Caption:           proto.String(text),
		Mimetype:          proto.String(mime),
		URL:               proto.String(uploaded.URL),
		DirectPath:        proto.String(uploaded.DirectPath),
		MediaKey:          uploaded.MediaKey,
		MediaKeyTimestamp: proto.Int64(time.Now().Unix()),
		FileEncSHA256:     uploaded.FileEncSHA256,
		FileSHA256:        uploaded.FileSHA256,
		FileLength:        proto.Uint64(uploaded.FileLength),
	}
	if len(thumb) > 0 {
		imgMsg.JPEGThumbnail = thumb
	}
	if width > 0 && height > 0 {
		imgMsg.Width = proto.Uint32(width)
		imgMsg.Height = proto.Uint32(height)
	}

	resp, err := cli.SendMessage(ctx, recipient, &waE2E.Message{
		ImageMessage: imgMsg,
	})
	if err != nil {
		m.traceAdd("WARN", "myWA/Send", "Image SendMessage to=%s failed: %v", recipient, err)
		return err
	}
	m.traceAdd("INFO", "myWA/Send", "Image SENT (1 tick server ack) id=%s to=%s chat=%s ts=%s timings=%+v",
		resp.ID, recipient, resp.Chat, resp.Timestamp.Format(time.RFC3339), resp.DebugTimings)
	return nil
}

// prepareImageForWhatsApp normalizes non-JPEG (e.g. WebP/PNG) or oversized (>1600px) images into
// baseline JPEG with a white background fill for alpha channels and builds a 160px JPEG thumbnail.
func prepareImageForWhatsApp(data []byte, origMime string) (outBytes []byte, outMime string, thumb []byte, width uint32, height uint32, converted bool) {
	fallbackMime := strings.TrimSpace(origMime)
	if fallbackMime == "" {
		fallbackMime = http.DetectContentType(data)
	}

	src, format, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return data, fallbackMime, nil, 0, 0, false
	}
	bounds := src.Bounds()
	origW, origH := bounds.Dx(), bounds.Dy()
	if origW <= 0 || origH <= 0 {
		return data, fallbackMime, nil, 0, 0, false
	}

	thumbW, thumbH := scaleFit(origW, origH, 160)
	thumb = encodeJPEGFromImage(src, thumbW, thumbH, 65)

	const maxMainDim = 1600
	if format != "jpeg" || origW > maxMainDim || origH > maxMainDim {
		tw, th := scaleFit(origW, origH, maxMainDim)
		if encoded := encodeJPEGFromImage(src, tw, th, 85); len(encoded) > 0 {
			return encoded, "image/jpeg", thumb, uint32(tw), uint32(th), true
		}
	}

	return data, "image/jpeg", thumb, uint32(origW), uint32(origH), false
}

func scaleFit(origW, origH, maxDim int) (int, int) {
	if origW <= maxDim && origH <= maxDim {
		return origW, origH
	}
	if origW >= origH {
		return maxDim, max(1, origH*maxDim/origW)
	}
	return max(1, origW*maxDim/origH), maxDim
}

func encodeJPEGFromImage(src image.Image, tw, th, quality int) []byte {
	dst := image.NewRGBA(image.Rect(0, 0, tw, th))
	draw.Draw(dst, dst.Bounds(), image.NewUniform(color.White), image.Point{}, draw.Src)
	draw.BiLinear.Scale(dst, dst.Bounds(), src, src.Bounds(), draw.Over, nil)

	var out bytes.Buffer
	if err := jpeg.Encode(&out, dst, &jpeg.Options{Quality: quality}); err != nil {
		return nil
	}
	return out.Bytes()
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}

func firstWord(s string) string {
	fields := strings.Fields(strings.TrimSpace(s))
	if len(fields) > 0 {
		return fields[0]
	}
	return ""
}
