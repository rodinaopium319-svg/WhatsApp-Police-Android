// Package wabridge wraps whatsmeow behind a small gomobile-friendly API
// for the WhatsApp Police Android app.
package wabridge

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/proto/waHistorySync"
	"go.mau.fi/whatsmeow/store/sqlstore"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	waLog "go.mau.fi/whatsmeow/util/log"
	"google.golang.org/protobuf/proto"
	_ "modernc.org/sqlite"
)

const maxMsgsPerChat = 500

// EventHandler is implemented in Kotlin; every callback carries one JSON object.
type EventHandler interface {
	OnEvent(json string)
}

type chatEntry struct {
	JID      string `json:"jid"`
	Name     string `json:"name"`
	IsGroup  bool   `json:"isGroup"`
	LastText string `json:"lastText"`
	LastTs   int64  `json:"lastTs"`
	Unread   int    `json:"unread"`
}

type msgEntry struct {
	ID         string `json:"id"`
	Chat       string `json:"chat"`
	Sender     string `json:"sender"`
	SenderName string `json:"senderName"`
	Text       string `json:"text"`
	QuotedText   string `json:"quotedText"`
	QuotedSender string `json:"quotedSender"`
	Ts         int64  `json:"ts"`
	FromMe     bool   `json:"fromMe"`
}

// Bridge is the single object the app talks to.
type Bridge struct {
	mu      sync.Mutex
	client  *whatsmeow.Client
	handler EventHandler
	dbDir   string

	chats  map[string]*chatEntry
	msgs   map[string][]*msgEntry
	seen   map[string]bool
	meJID  string
	linked bool

	pairingOK bool
	saveTimer *time.Timer
}

func NewBridge(dbDir string, handler EventHandler) (*Bridge, error) {
	if dbDir == "" {
		return nil, fmt.Errorf("dbDir is required")
	}
	if err := os.MkdirAll(dbDir, 0o755); err != nil {
		return nil, err
	}
	b := &Bridge{
		handler: handler,
		dbDir:   dbDir,
		chats:   make(map[string]*chatEntry),
		msgs:    make(map[string][]*msgEntry),
		seen:    make(map[string]bool),
	}
	b.load()
	return b, nil
}

// Start connects to WhatsApp. Safe to call once; later calls are no-ops.
func (b *Bridge) Start() error {
	b.mu.Lock()
	if b.client != nil {
		b.mu.Unlock()
		return nil
	}
	b.mu.Unlock()

	ctx := context.Background()
	dbPath := filepath.Join(b.dbDir, "wa.db")
	container, err := sqlstore.New(ctx, "sqlite", "file:"+dbPath+"?_pragma=foreign_keys(1)", waLog.Noop)
	if err != nil {
		return err
	}
	deviceStore, err := container.GetFirstDevice(ctx)
	if err != nil {
		return err
	}
	client := whatsmeow.NewClient(deviceStore, waLog.Noop)
	client.AddEventHandler(b.onEvent)

	b.mu.Lock()
	b.client = client
	b.linked = client.Store.ID != nil
	if client.Store.ID != nil {
		b.meJID = client.Store.ID.String()
	}
	b.mu.Unlock()

	if err := client.Connect(); err != nil {
		return err
	}
	if b.IsLinked() {
		b.emit(map[string]any{"type": "state", "state": "connected", "me": b.me()})
	}
	return nil
}

// Stop disconnects. The bridge cannot be restarted after Stop.
func (b *Bridge) Stop() {
	b.mu.Lock()
	c := b.client
	b.mu.Unlock()
	if c != nil {
		c.Disconnect()
	}
}

// IsLinked reports whether a WhatsApp session exists.
func (b *Bridge) IsLinked() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.linked
}

// RequestPairingCode asks WhatsApp for an 8-character pairing code.
// Call it after the bridge reports state=awaiting_phone.
func (b *Bridge) RequestPairingCode(phone string) (string, error) {
	b.mu.Lock()
	c := b.client
	ready := b.pairingOK
	b.mu.Unlock()
	if c == nil {
		return "", fmt.Errorf("bridge not started")
	}
	if c.Store.ID != nil {
		return "", fmt.Errorf("already linked")
	}
	if !ready {
		return "", fmt.Errorf("connection not ready yet, try again in a few seconds")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	code, err := c.PairPhone(ctx, phone, true, whatsmeow.PairClientChrome, "Chrome (Linux)")
	if err != nil {
		return "", err
	}
	b.emit(map[string]any{"type": "pairing", "code": code})
	return code, nil
}

// quote is the message being replied to.
type quote struct{ ID, Sender, Text string }

// SendMessage sends a text message and returns its ID.
func (b *Bridge) SendMessage(chatJID, text string) (string, error) {
	return b.send(chatJID, text, nil)
}

// SendReply sends a text message quoting an earlier message.
func (b *Bridge) SendReply(chatJID, text, quotedID, quotedSender, quotedText string) (string, error) {
	if quotedID == "" {
		return b.send(chatJID, text, nil)
	}
	return b.send(chatJID, text, &quote{ID: quotedID, Sender: quotedSender, Text: quotedText})
}

func (b *Bridge) send(chatJID, text string, q *quote) (string, error) {
	b.mu.Lock()
	c := b.client
	b.mu.Unlock()
	if c == nil {
		return "", fmt.Errorf("bridge not started")
	}
	jid, err := types.ParseJID(chatJID)
	if err != nil {
		return "", err
	}
	var msg *waE2E.Message
	if q == nil {
		msg = &waE2E.Message{Conversation: proto.String(text)}
	} else {
		ci := &waE2E.ContextInfo{StanzaID: proto.String(q.ID)}
		if q.Sender != "" {
			ci.Participant = proto.String(q.Sender)
		}
		if q.Text != "" {
			ci.QuotedMessage = &waE2E.Message{Conversation: proto.String(q.Text)}
		}
		msg = &waE2E.Message{ExtendedTextMessage: &waE2E.ExtendedTextMessage{Text: proto.String(text), ContextInfo: ci}}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	resp, err := c.SendMessage(ctx, jid, msg)
	if err != nil {
		return "", err
	}
	entry := &msgEntry{
		ID:     resp.ID,
		Chat:   chatJID,
		Sender: b.me(),
		Text:   text,
		Ts:     time.Now().Unix(),
		FromMe: true,
	}
	if q != nil {
		entry.QuotedText = q.Text
		entry.QuotedSender = q.Sender
	}
	b.addMsg(entry)
	b.emit(map[string]any{"type": "message", "chat": chatJID})
	b.emit(map[string]any{"type": "chats"})
	b.scheduleSave()
	return resp.ID, nil
}

// quoteOf pulls the quoted-message info out of an incoming message.
func quoteOf(m *waE2E.Message) (id, sender, text string) {
	if m == nil {
		return
	}
	var ci *waE2E.ContextInfo
	switch {
	case m.GetExtendedTextMessage() != nil:
		ci = m.GetExtendedTextMessage().GetContextInfo()
	case m.GetImageMessage() != nil:
		ci = m.GetImageMessage().GetContextInfo()
	case m.GetVideoMessage() != nil:
		ci = m.GetVideoMessage().GetContextInfo()
	case m.GetAudioMessage() != nil:
		ci = m.GetAudioMessage().GetContextInfo()
	case m.GetDocumentMessage() != nil:
		ci = m.GetDocumentMessage().GetContextInfo()
	case m.GetStickerMessage() != nil:
		ci = m.GetStickerMessage().GetContextInfo()
	}
	if ci == nil {
		return "", "", ""
	}
	id = ci.GetStanzaID()
	sender = ci.GetParticipant()
	if qm := ci.GetQuotedMessage(); qm != nil {
		text, _ = extractText(qm)
	}
	return id, sender, text
}

// GetChatsJSON returns the chat list, newest activity first.
func (b *Bridge) GetChatsJSON() string {
	b.mu.Lock()
	list := make([]*chatEntry, 0, len(b.chats))
	for _, c := range b.chats {
		cp := *c
		list = append(list, &cp)
	}
	b.mu.Unlock()
	sort.Slice(list, func(i, j int) bool { return list[i].LastTs > list[j].LastTs })
	out, err := json.Marshal(list)
	if err != nil {
		return "[]"
	}
	return string(out)
}

// GetMessagesJSON returns up to limit newest messages of a chat, oldest first,
// and clears the chat's unread counter.
func (b *Bridge) GetMessagesJSON(chatJID string, limit int) string {
	b.mu.Lock()
	if c, ok := b.chats[chatJID]; ok && c.Unread != 0 {
		c.Unread = 0
		b.scheduleSaveLocked()
	}
	msgs := b.msgs[chatJID]
	if limit > 0 && len(msgs) > limit {
		msgs = msgs[len(msgs)-limit:]
	}
	cp := make([]*msgEntry, len(msgs))
	copy(cp, msgs)
	b.mu.Unlock()
	out, err := json.Marshal(cp)
	if err != nil {
		return "[]"
	}
	return string(out)
}

// Logout unlinks the device from WhatsApp.
func (b *Bridge) Logout() error {
	b.mu.Lock()
	c := b.client
	b.mu.Unlock()
	if c == nil {
		return fmt.Errorf("bridge not started")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	return c.Logout(ctx)
}

// ---------------- events ----------------

func (b *Bridge) onEvent(evt interface{}) {
	switch v := evt.(type) {
	case *events.QR:
		b.mu.Lock()
		b.pairingOK = true
		b.mu.Unlock()
		b.emit(map[string]any{"type": "state", "state": "awaiting_phone"})
	case *events.PairSuccess:
		b.mu.Lock()
		b.linked = true
		b.meJID = v.ID.String()
		b.mu.Unlock()
		b.emit(map[string]any{"type": "state", "state": "connected", "me": v.ID.String(), "meName": b.meName()})
	case *events.PairError:
		b.emit(map[string]any{"type": "pair_error", "error": v.Error.Error()})
	case *events.Connected:
		b.mu.Lock()
		b.linked = true
		if b.client != nil && b.client.Store.ID != nil {
			b.meJID = b.client.Store.ID.String()
		}
		b.mu.Unlock()
		b.emit(map[string]any{"type": "state", "state": "connected", "me": b.me(), "meName": b.meName()})
	case *events.Disconnected:
		b.emit(map[string]any{"type": "state", "state": "disconnected"})
	case *events.LoggedOut:
		b.mu.Lock()
		b.linked = false
		b.mu.Unlock()
		b.emit(map[string]any{"type": "state", "state": "logged_out"})
	case *events.Message:
		b.handleMessage(&v.Info, v.Message)
	case *events.HistorySync:
		go b.handleHistorySync(v.Data)
	case *events.OfflineSyncCompleted:
		b.emit(map[string]any{"type": "chats"})
	}
}

// ---------------- messages ----------------

func skipChat(jid string) bool {
	return strings.Contains(jid, "@broadcast") || strings.Contains(jid, "@newsletter") || jid == ""
}

func caption(prefix, cap string) string {
	if cap != "" {
		return prefix + " " + cap
	}
	return prefix
}

func extractText(m *waE2E.Message) (string, bool) {
	if m == nil {
		return "", false
	}
	if t := m.GetConversation(); t != "" {
		return t, true
	}
	if et := m.GetExtendedTextMessage(); et != nil && et.GetText() != "" {
		return et.GetText(), true
	}
	if im := m.GetImageMessage(); im != nil {
		return caption("[photo]", im.GetCaption()), true
	}
	if vm := m.GetVideoMessage(); vm != nil {
		return caption("[video]", vm.GetCaption()), true
	}
	if am := m.GetAudioMessage(); am != nil {
		if am.GetPTT() {
			return "[voice]", true
		}
		return "[audio]", true
	}
	if dm := m.GetDocumentMessage(); dm != nil {
		return caption("[file]", dm.GetCaption()), true
	}
	if m.GetStickerMessage() != nil {
		return "[sticker]", true
	}
	if m.GetLocationMessage() != nil || m.GetLiveLocationMessage() != nil {
		return "[location]", true
	}
	if m.GetContactMessage() != nil || m.GetContactsArrayMessage() != nil {
		return "[contact]", true
	}
	if pm := m.GetPollCreationMessage(); pm != nil {
		return caption("[poll]", pm.GetName()), true
	}
	// reactions, protocol messages, edits, etc. are skipped in v1
	return "", false
}

func (b *Bridge) handleMessage(info *types.MessageInfo, msg *waE2E.Message) {
	text, ok := extractText(msg)
	if !ok {
		return
	}
	chatJID := info.Chat.String()
	if skipChat(chatJID) {
		return
	}
	_, qSender, qText := quoteOf(msg)
	m := &msgEntry{
		ID:           info.ID,
		Chat:         chatJID,
		Sender:       info.Sender.String(),
		SenderName:   info.PushName,
		Text:         text,
		QuotedText:   qText,
		QuotedSender: qSender,
		Ts:           info.Timestamp.Unix(),
		FromMe:       info.IsFromMe,
	}
	if m.ID == "" {
		return
	}
	if !b.addMsg(m) {
		return
	}
	if !info.IsGroup && info.PushName != "" {
		b.setChatProps(chatJID, info.PushName, false)
	}
	b.emit(map[string]any{"type": "message", "chat": chatJID})
	b.emit(map[string]any{"type": "chats"})
	b.scheduleSave()
}

func (b *Bridge) handleHistorySync(data *waHistorySync.HistorySync) {
	if data == nil {
		return
	}
	added := 0
	for _, conv := range data.GetConversations() {
		jid := conv.GetID()
		if skipChat(jid) {
			continue
		}
		isGroup := strings.HasSuffix(jid, "@g.us")
		name := conv.GetDisplayName()
		if name == "" {
			name = conv.GetName()
		}
		b.ensureChat(jid, isGroup)
		if name != "" {
			b.setChatProps(jid, name, isGroup)
		}
		for _, hm := range conv.GetMessages() {
			wmi := hm.GetMessage()
			if wmi == nil {
				continue
			}
			key := wmi.GetKey()
			text, ok := extractText(wmi.GetMessage())
			if key == nil || !ok {
				continue
			}
			id := key.GetID()
			if id == "" {
				continue
			}
			fromMe := key.GetFromMe()
			sender := key.GetParticipant()
			if sender == "" {
				if fromMe {
					sender = b.me()
				} else {
					sender = jid
				}
			}
			_, qSender, qText := quoteOf(wmi.GetMessage())
			if b.addMsg(&msgEntry{
				ID:           id,
				Chat:         jid,
				Sender:       sender,
				SenderName:   wmi.GetPushName(),
				Text:         text,
				QuotedText:   qText,
				QuotedSender: qSender,
				Ts:           int64(wmi.GetMessageTimestamp()),
				FromMe:       fromMe,
			}) {
				added++
			}
		}
	}
	if added > 0 {
		b.sortAll()
		b.emit(map[string]any{"type": "chats"})
		b.scheduleSave()
	}
}

// ---------------- store ----------------

func (b *Bridge) me() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.meJID
}

func (b *Bridge) meName() string {
	b.mu.Lock()
	c := b.client
	b.mu.Unlock()
	if c == nil {
		return ""
	}
	return c.Store.PushName
}

func (b *Bridge) ensureChatLocked(jid string, isGroup bool) *chatEntry {
	c, ok := b.chats[jid]
	if !ok {
		c = &chatEntry{JID: jid, IsGroup: isGroup}
		b.chats[jid] = c
	}
	if c.Name == "" {
		c.Name = displayJID(jid)
	}
	return c
}

func (b *Bridge) ensureChat(jid string, isGroup bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.ensureChatLocked(jid, isGroup)
}

func (b *Bridge) setChatProps(jid, name string, isGroup bool) {
	b.mu.Lock()
	c := b.ensureChatLocked(jid, isGroup)
	c.Name = name
	c.IsGroup = isGroup
	b.mu.Unlock()
}

func displayJID(jid string) string {
	user := strings.SplitN(jid, "@", 2)[0]
	user = strings.SplitN(user, ":", 2)[0]
	if strings.HasSuffix(jid, "@g.us") {
		return "Group " + user
	}
	return "+" + user
}

// addMsg inserts a message, deduping by ID. Returns false for duplicates.
func (b *Bridge) addMsg(m *msgEntry) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.seen[m.ID] {
		return false
	}
	b.seen[m.ID] = true
	c := b.ensureChatLocked(m.Chat, strings.HasSuffix(m.Chat, "@g.us"))
	list := b.msgs[m.Chat]
	// keep chronological order (history sync arrives newest-first)
	i := len(list)
	for i > 0 && list[i-1].Ts > m.Ts {
		i--
	}
	list = append(list, nil)
	copy(list[i+1:], list[i:])
	list[i] = m
	if len(list) > maxMsgsPerChat {
		dropped := list[:len(list)-maxMsgsPerChat]
		for _, d := range dropped {
			delete(b.seen, d.ID)
		}
		list = list[len(list)-maxMsgsPerChat:]
	}
	b.msgs[m.Chat] = list
	c.LastText = m.Text
	c.LastTs = m.Ts
	if !m.FromMe {
		c.Unread++
	}
	return true
}

func (b *Bridge) sortAll() {
	b.mu.Lock()
	defer b.mu.Unlock()
	for jid, list := range b.msgs {
		sort.SliceStable(list, func(i, j int) bool { return list[i].Ts < list[j].Ts })
		if len(list) > maxMsgsPerChat {
			list = list[len(list)-maxMsgsPerChat:]
			b.msgs[jid] = list
		}
	}
}

// ---------------- persistence ----------------

func (b *Bridge) load() {
	chatsPath := filepath.Join(b.dbDir, "chats.json")
	if data, err := os.ReadFile(chatsPath); err == nil {
		var list []*chatEntry
		if json.Unmarshal(data, &list) == nil {
			for _, c := range list {
				if c != nil && c.JID != "" {
					b.chats[c.JID] = c
				}
			}
		}
	}
	msgsPath := filepath.Join(b.dbDir, "msgs.json")
	if data, err := os.ReadFile(msgsPath); err == nil {
		var m map[string][]*msgEntry
		if json.Unmarshal(data, &m) == nil {
			for jid, list := range m {
				b.msgs[jid] = list
				for _, msg := range list {
					if msg != nil && msg.ID != "" {
						b.seen[msg.ID] = true
					}
				}
			}
		}
	}
}

func (b *Bridge) scheduleSave() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.scheduleSaveLocked()
}

func (b *Bridge) scheduleSaveLocked() {
	if b.saveTimer != nil {
		b.saveTimer.Stop()
	}
	b.saveTimer = time.AfterFunc(time.Second, b.save)
}

func (b *Bridge) save() {
	b.mu.Lock()
	chats := make([]*chatEntry, 0, len(b.chats))
	for _, c := range b.chats {
		cp := *c
		chats = append(chats, &cp)
	}
	msgs := b.msgs
	dir := b.dbDir
	b.mu.Unlock()

	if data, err := json.Marshal(chats); err == nil {
		_ = os.WriteFile(filepath.Join(dir, "chats.json.tmp"), data, 0o600)
		_ = os.Rename(filepath.Join(dir, "chats.json.tmp"), filepath.Join(dir, "chats.json"))
	}
	if data, err := json.Marshal(msgs); err == nil {
		_ = os.WriteFile(filepath.Join(dir, "msgs.json.tmp"), data, 0o600)
		_ = os.Rename(filepath.Join(dir, "msgs.json.tmp"), filepath.Join(dir, "msgs.json"))
	}
}

// ---------------- plumbing ----------------

func (b *Bridge) emit(evt map[string]any) {
	if b.handler == nil {
		return
	}
	data, err := json.Marshal(evt)
	if err != nil {
		return
	}
	b.handler.OnEvent(string(data))
}
