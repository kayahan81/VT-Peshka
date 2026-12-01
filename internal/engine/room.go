package engine

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"log"
	"strings"
	"sync"
	"time"

	"peshka/internal/store"
)

var (
	ErrNotFound = errors.New("комната не найдена")
	ErrBadKey   = errors.New("неверный мастер-ключ")
	ErrClosed   = errors.New("комната закрыта")
)

// Client — одно живое соединение. В сокет пишет другая горутина.
type Client struct {
	member Member
	send   chan []byte
}

func NewClient(m Member) *Client {
	return &Client{member: m, send: make(chan []byte, 64)}
}

func (c *Client) Out() <-chan []byte { return c.send }

func (c *Client) push(b []byte) {
	if len(b) == 0 {
		return
	}
	select {
	case c.send <- b:
	default:
		select {
		case <-c.send:
		default:
		}
		select {
		case c.send <- b:
		default:
		}
	}
}

type helloMsg struct {
	T    string        `json:"t"`
	Me   Member        `json:"me"`
	Chat []ChatMessage `json:"chat"`
}

type stateMsg struct {
	T   string `json:"t"`
	Now int64  `json:"now"`
	S   State  `json:"s"`
}

type chatWire struct {
	T string      `json:"t"`
	M ChatMessage `json:"m"`
}

type chatDelMsg struct {
	T  string `json:"t"`
	ID int64  `json:"id"`
}

type errMsg struct {
	T string `json:"t"`
	E string `json:"e"`
}

// Room сериализует все изменения стола в одной горутине.
type Room struct {
	ID string

	key     string
	st      State
	members map[string]Member
	clients map[*Client]struct{}
	db      *store.Store
	dirty   bool

	ops     chan func()
	stop    chan struct{}
	stopped chan struct{}
	once    sync.Once
}

func newRoom(id, key string, st State, members map[string]Member, db *store.Store) *Room {
	Normalize(&st)
	if members == nil {
		members = map[string]Member{}
	}
	r := &Room{
		ID:      id,
		key:     key,
		st:      st,
		members: members,
		clients: map[*Client]struct{}{},
		db:      db,
		ops:     make(chan func()),
		stop:    make(chan struct{}),
		stopped: make(chan struct{}),
	}
	go r.loop()
	return r
}

func (r *Room) loop() {
	tick := time.NewTicker(2 * time.Second)
	defer tick.Stop()
	defer close(r.stopped)
	for {
		select {
		case <-r.stop:
			if r.dirty {
				r.persist()
			}
			return
		case fn := <-r.ops:
			fn()
		case <-tick.C:
			if r.dirty && r.persist() {
				r.dirty = false
			}
		}
	}
}

func (r *Room) Stop() {
	r.once.Do(func() { close(r.stop) })
	<-r.stopped
}

func (r *Room) Do(ctx context.Context, fn func()) error {
	done := make(chan struct{})
	op := func() {
		defer close(done)
		defer func() {
			if rec := recover(); rec != nil {
				log.Printf("комната %s: %v", r.ID, rec)
			}
		}()
		fn()
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-r.stopped:
		return ErrClosed
	case r.ops <- op:
	}
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		<-done
		return ctx.Err()
	}
}

func (r *Room) persist() bool {
	raw, err := json.Marshal(r.st)
	if err != nil {
		log.Printf("комната %s: снимок: %v", r.ID, err)
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := r.db.SaveState(ctx, r.ID, raw); err != nil {
		log.Printf("комната %s: запись: %v", r.ID, err)
		return false
	}
	return true
}

func (r *Room) Bind(ctx context.Context, token string) (Member, bool, error) {
	var (
		m  Member
		ok bool
	)
	err := r.Do(ctx, func() {
		m, ok = r.members[token]
	})
	return m, ok, err
}

func (r *Room) Join(ctx context.Context, name, key string) (token string, master bool, err error) {
	var jerr error
	err = r.Do(ctx, func() {
		token, master, jerr = r.join(ctx, name, key)
	})
	if err != nil {
		return "", false, err
	}
	return token, master, jerr
}

func (r *Room) Attach(ctx context.Context, c *Client) error {
	return r.Do(ctx, func() { r.attach(ctx, c) })
}

func (r *Room) Detach(ctx context.Context, c *Client) error {
	return r.Do(ctx, func() { r.detach(c) })
}

func (r *Room) Handle(ctx context.Context, c *Client, msg Msg) error {
	return r.Do(ctx, func() { r.handle(c, msg) })
}

func (r *Room) join(ctx context.Context, name, key string) (string, bool, error) {
	name = cleanName(name, 32)
	m := Member{Name: name}
	if key != "" {
		if !sameKey(key, r.key) {
			return "", false, ErrBadKey
		}
		m.ID = newID(4)
		m.Master = true
	} else {
		if len(r.st.Boards) == 0 {
			return "", false, ErrNotFound
		}
		first := r.st.Boards[0].ID
		p := Player{
			ID:      newID(4),
			Name:    name,
			Color:   palette[len(r.st.Players)%len(palette)],
			Board:   first,
			Allowed: []string{first},
		}
		r.st.Players = append(r.st.Players, p)
		m.ID = p.ID
	}
	var state []byte
	if !m.Master {
		raw, err := json.Marshal(r.st)
		if err != nil {
			r.st.Players = r.st.Players[:len(r.st.Players)-1]
			return "", false, err
		}
		state = raw
	}
	token := newID(16)
	if err := r.db.AddMember(ctx, token, r.ID, m.ID, m.Name, m.Master, state); err != nil {
		if !m.Master {
			r.st.Players = r.st.Players[:len(r.st.Players)-1]
		}
		return "", false, err
	}
	r.members[token] = m
	if !m.Master {
		r.dirty = false
		r.broadcastState()
	}
	return token, m.Master, nil
}

func (r *Room) attach(ctx context.Context, c *Client) {
	r.clients[c] = struct{}{}
	hist, err := r.db.RecentMessages(ctx, r.ID, 200)
	if err != nil {
		log.Printf("комната %s: история чата: %v", r.ID, err)
		hist = nil
	}
	if hist == nil {
		hist = []store.Message{}
	}
	c.push(marshal(helloMsg{T: "hello", Me: c.member, Chat: toChat(hist)}))
	c.push(r.statePayload(c.member))
}

func (r *Room) detach(c *Client) {
	delete(r.clients, c)
	if len(r.clients) == 0 && r.dirty && r.persist() {
		r.dirty = false
	}
}

func (r *Room) handle(c *Client, msg Msg) {
	switch msg.Op {
	case "chat":
		r.say(c, msg.Text)
		return
	case "chat.del":
		r.deleteChat(c, msg.N)
		return
	}
	if Apply(&r.st, c.member, msg) {
		r.dirty = true
		r.broadcastState()
	}
}

func chatBody(text string) (string, string) {
	text = strings.TrimSpace(text)
	if text == "" {
		return "", ""
	}
	if len(text) > 2000 {
		return "", "Сообщение длиннее 2000 байт. Сократите текст и отправьте снова."
	}
	return text, ""
}

func (r *Room) say(c *Client, text string) {
	var errText string
	text, errText = chatBody(text)
	if text == "" {
		if errText != "" {
			c.push(marshal(errMsg{T: "err", E: errText}))
		}
		return
	}
	roll := false
	if isRoll(text) {
		out, e := Roll(text, cryptoFace)
		if e != "" {
			c.push(marshal(errMsg{T: "err", E: e}))
			return
		}
		text, roll = out, true
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	saved, err := r.db.AddMessage(ctx, r.ID, c.member.ID, c.member.Name, text, roll)
	if err != nil {
		log.Printf("комната %s: чат: %v", r.ID, err)
		c.push(marshal(errMsg{T: "err", E: "Не удалось записать сообщение в базу. Повторите отправку."}))
		return
	}
	r.broadcast(marshal(chatWire{T: "chat", M: toOne(saved)}))
}

func (r *Room) deleteChat(c *Client, id int64) {
	if id <= 0 {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ok, err := r.db.DeleteMessage(ctx, r.ID, id, c.member.ID, c.member.Master)
	if err != nil {
		log.Printf("комната %s: удаление сообщения: %v", r.ID, err)
		return
	}
	if ok {
		r.broadcast(marshal(chatDelMsg{T: "chatdel", ID: id}))
	}
}

func (r *Room) broadcastState() {
	for c := range r.clients {
		c.push(r.statePayload(c.member))
	}
}

func (r *Room) statePayload(m Member) []byte {
	return marshal(stateMsg{T: "state", Now: now().UnixMilli(), S: View(r.st, m)})
}

func (r *Room) broadcast(b []byte) {
	for c := range r.clients {
		c.push(b)
	}
}

func toChat(in []store.Message) []ChatMessage {
	out := make([]ChatMessage, len(in))
	for i, m := range in {
		out[i] = toOne(m)
	}
	return out
}

func toOne(m store.Message) ChatMessage {
	return ChatMessage{ID: m.ID, Author: m.Author, Name: m.Name, Text: m.Text, Roll: m.Roll, TS: m.TS}
}

func sameKey(got, want string) bool {
	if len(got) != len(want) {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(got), []byte(want)) == 1
}
