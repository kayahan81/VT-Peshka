package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"math/big"
	"net/http"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/jackc/pgx/v5/pgxpool"
)

const schema = `
CREATE TABLE IF NOT EXISTS rooms(id text PRIMARY KEY, master_key text NOT NULL, state jsonb NOT NULL, updated_at timestamptz NOT NULL DEFAULT now());
CREATE TABLE IF NOT EXISTS members(token text PRIMARY KEY, room_id text NOT NULL REFERENCES rooms ON DELETE CASCADE, id text NOT NULL, name text NOT NULL, master bool NOT NULL);
CREATE TABLE IF NOT EXISTS messages(id bigserial PRIMARY KEY, room_id text NOT NULL REFERENCES rooms ON DELETE CASCADE, author text NOT NULL, name text NOT NULL, text text NOT NULL, roll bool NOT NULL DEFAULT false, ts timestamptz NOT NULL DEFAULT now());
CREATE INDEX IF NOT EXISTS messages_room ON messages(room_id, id);
CREATE TABLE IF NOT EXISTS assets(id text PRIMARY KEY, room_id text NOT NULL REFERENCES rooms ON DELETE CASCADE, mime text NOT NULL, data bytea NOT NULL);`

// ---------- модель ----------

type Pt [2]float64
type Stroke struct {
	ID  string  `json:"id"`
	Pts []Pt    `json:"pts"`
	C   string  `json:"c"`
	W   float64 `json:"w"`
	By  string  `json:"by"`
}
type Wall struct {
	ID  string `json:"id"`
	Pts []Pt   `json:"pts"`
}
type Token struct {
	ID     string  `json:"id"`
	Char   string  `json:"char"`
	Name   string  `json:"name"`
	Img    string  `json:"img"`
	X      float64 `json:"x"`
	Y      float64 `json:"y"`
	Owner  string  `json:"owner"`
	Hidden bool    `json:"hidden"`
}
type Board struct {
	ID     string   `json:"id"`
	Name   string   `json:"name"`
	Cell   int      `json:"cell"`
	W      int      `json:"w"`
	H      int      `json:"h"`
	Img    string   `json:"img"`
	Notes  []Stroke `json:"notes"`
	Master []Stroke `json:"master"`
	Walls  []Wall   `json:"walls"`
	Tokens []Token  `json:"tokens"`
}
type Char struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Img   string `json:"img"`
	Owner string `json:"owner"`
}
type Player struct {
	ID      string   `json:"id"`
	Name    string   `json:"name"`
	Color   string   `json:"color"`
	Board   string   `json:"board"`
	Allowed []string `json:"allowed"`
}
type Track struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Src  string `json:"src"`
}
type Music struct {
	Track   string  `json:"track"`
	Playing bool    `json:"playing"`
	Pos     float64 `json:"pos"`
	Since   int64   `json:"since"`
}
type State struct {
	Boards  []*Board  `json:"boards"`
	Players []*Player `json:"players"`
	Chars   []*Char   `json:"chars"`
	Tracks  []*Track  `json:"tracks"`
	Music   Music     `json:"music"`
}

func (s *State) board(id string) *Board {
	for _, b := range s.Boards {
		if b.ID == id {
			return b
		}
	}
	return nil
}
func (s *State) player(id string) *Player {
	for _, p := range s.Players {
		if p.ID == id {
			return p
		}
	}
	return nil
}
func (s *State) char(id string) *Char {
	for _, c := range s.Chars {
		if c.ID == id {
			return c
		}
	}
	return nil
}
func (s *State) track(id string) *Track {
	for _, t := range s.Tracks {
		if t.ID == id {
			return t
		}
	}
	return nil
}
func (b *Board) token(id string) *Token {
	for i := range b.Tokens {
		if b.Tokens[i].ID == id {
			return &b.Tokens[i]
		}
	}
	return nil
}
func (b *Board) layer(name string, master bool) *[]Stroke {
	switch {
	case name == "notes":
		return &b.Notes
	case name == "master" && master:
		return &b.Master
	}
	return nil
}

func newBoard(name string) *Board {
	return &Board{ID: rid(4), Name: name, Cell: 50, W: 2000, H: 1500,
		Notes: []Stroke{}, Master: []Stroke{}, Walls: []Wall{}, Tokens: []Token{}}
}
func newState() State {
	return State{Boards: []*Board{newBoard("Доска 1")}, Players: []*Player{}, Chars: []*Char{}, Tracks: []*Track{}}
}

// ---------- утилиты ----------

func rid(n int) string {
	b := make([]byte, n)
	rand.Read(b)
	return hex.EncodeToString(b)
}
func clip(s string, n int) string {
	s = strings.TrimSpace(s)
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}
func clampI(v, lo, hi int) int         { return max(lo, min(hi, v)) }
func clampF(v, lo, hi float64) float64 { return max(lo, min(hi, v)) }
func assetURL(s string) string {
	if strings.HasPrefix(s, "/api/asset/") && len(s) < 80 {
		return s
	}
	return ""
}
func trackSrc(s string) string {
	if a := assetURL(s); a != "" {
		return a
	}
	if (strings.HasPrefix(s, "https://") || strings.HasPrefix(s, "http://")) && len(s) < 500 {
		return s
	}
	return ""
}

var colorRe = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)
var palette = []string{"#d33", "#27a", "#2a6", "#c80", "#92c", "#0aa", "#a52", "#668"}

func validPts(p []Pt, lo, hi int) bool { return len(p) >= lo && len(p) <= hi }

// ---------- комната ----------

type Member struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Master bool   `json:"master"`
}
type Client struct {
	m    Member
	send chan []byte
}

func (c *Client) push(v any) {
	b, err := json.Marshal(v)
	if err != nil {
		return
	}
	select {
	case c.send <- b:
	default: // медленный клиент: пропускаем, следующий снимок состояния всё исправит
	}
}

type Room struct {
	mu       sync.Mutex
	id, key  string
	st       State
	members  map[string]Member
	clients  map[*Client]bool
	flushing bool
	saving   bool
}

var (
	db      *pgxpool.Pool
	rooms   = map[string]*Room{}
	roomsMu sync.Mutex
)

func getRoom(ctx context.Context, id string) *Room {
	roomsMu.Lock()
	defer roomsMu.Unlock()
	if r := rooms[id]; r != nil {
		return r
	}
	r := &Room{id: id, members: map[string]Member{}, clients: map[*Client]bool{}}
	var raw []byte
	if db.QueryRow(ctx, `SELECT master_key, state FROM rooms WHERE id=$1`, id).Scan(&r.key, &raw) != nil {
		return nil
	}
	if json.Unmarshal(raw, &r.st) != nil {
		return nil
	}
	rows, err := db.Query(ctx, `SELECT token, id, name, master FROM members WHERE room_id=$1`, id)
	if err != nil {
		return nil
	}
	defer rows.Close()
	for rows.Next() {
		var t string
		var m Member
		if rows.Scan(&t, &m.ID, &m.Name, &m.Master) == nil {
			r.members[t] = m
		}
	}
	rooms[id] = r
	return r
}

// dirty вызывается под r.mu: рассылка снимков не чаще 20 раз/с, запись в БД не чаще раза в 2 с.
func (r *Room) dirty() {
	if !r.flushing {
		r.flushing = true
		time.AfterFunc(50*time.Millisecond, r.flush)
	}
	if !r.saving {
		r.saving = true
		time.AfterFunc(2*time.Second, r.save)
	}
}
func (r *Room) flush() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.flushing = false
	for c := range r.clients {
		c.push(r.view(c))
	}
}
func (r *Room) save() {
	r.mu.Lock()
	r.saving = false
	raw, _ := json.Marshal(r.st)
	r.mu.Unlock()
	if _, err := db.Exec(context.Background(), `UPDATE rooms SET state=$2, updated_at=now() WHERE id=$1`, r.id, raw); err != nil {
		log.Println("save:", err)
	}
}
func (r *Room) broadcast(v any) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for c := range r.clients {
		c.push(v)
	}
}

// view вызывается под r.mu. Игрок не получает слой мастера, скрытые токены и недоступные доски.
func (r *Room) view(cl *Client) map[string]any {
	out := func(s State) map[string]any {
		return map[string]any{"t": "state", "now": time.Now().UnixMilli(), "s": s}
	}
	if cl.m.Master {
		return out(r.st)
	}
	v := r.st
	me := v.player(cl.m.ID)
	v.Boards = []*Board{}
	if me == nil {
		return out(v)
	}
	for _, b := range r.st.Boards {
		if !slices.Contains(me.Allowed, b.ID) {
			continue
		}
		if b.ID != me.Board {
			v.Boards = append(v.Boards, &Board{ID: b.ID, Name: b.Name})
			continue
		}
		nb := *b
		nb.Master = nil
		nb.Tokens = []Token{}
		for _, t := range b.Tokens {
			if !t.Hidden || t.Owner == me.ID {
				nb.Tokens = append(nb.Tokens, t)
			}
		}
		v.Boards = append(v.Boards, &nb)
	}
	return out(v)
}

func (r *Room) join(cl *Client) {
	hist := loadChat(r.id)
	r.mu.Lock()
	defer r.mu.Unlock()
	r.clients[cl] = true
	cl.push(map[string]any{"t": "hello", "me": cl.m, "chat": hist})
	cl.push(r.view(cl))
}
func (r *Room) leave(cl *Client) {
	r.mu.Lock()
	delete(r.clients, cl)
	r.mu.Unlock()
}

// ---------- сообщения клиента ----------

type Msg struct {
	Op     string  `json:"op"`
	Board  string  `json:"board"`
	ID     string  `json:"id"`
	N      int64   `json:"n"`
	Layer  string  `json:"layer"`
	Pts    []Pt    `json:"pts"`
	Stroke *Stroke `json:"stroke"`
	X      float64 `json:"x"`
	Y      float64 `json:"y"`
	Name   string  `json:"name"`
	Img    string  `json:"img"`
	Src    string  `json:"src"`
	Owner  string  `json:"owner"`
	Char   string  `json:"char"`
	Text   string  `json:"text"`
	Cell   int     `json:"cell"`
	W      int     `json:"w"`
	H      int     `json:"h"`
	On     bool    `json:"on"`
}

func (r *Room) handle(cl *Client, m *Msg) {
	switch m.Op {
	case "chat":
		r.chat(cl, m.Text)
		return
	case "chat.del":
		r.chatDel(cl, m.N)
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	s, master := &r.st, cl.m.Master
	me := s.player(cl.m.ID)
	if !master && me == nil {
		return
	}
	b := s.board(m.Board)
	can := b != nil && (master || me.Board == b.ID)

	switch m.Op {
	// --- доски ---
	case "board.add":
		if master {
			n := clip(m.Name, 60)
			if n == "" {
				n = fmt.Sprintf("Доска %d", len(s.Boards)+1)
			}
			s.Boards = append(s.Boards, newBoard(n))
		}
	case "board.rename":
		if n := clip(m.Name, 60); master && b != nil && n != "" {
			b.Name = n
		}
	case "board.set":
		if master && b != nil {
			b.Cell, b.W, b.H = clampI(m.Cell, 10, 500), clampI(m.W, 100, 20000), clampI(m.H, 100, 20000)
			b.Img = assetURL(m.Img)
		}
	case "board.del":
		if master && b != nil && len(s.Boards) > 1 {
			s.Boards = slices.DeleteFunc(s.Boards, func(x *Board) bool { return x.ID == b.ID })
			first := s.Boards[0].ID
			for _, p := range s.Players {
				p.Allowed = slices.DeleteFunc(p.Allowed, func(x string) bool { return x == b.ID })
				if len(p.Allowed) == 0 {
					p.Allowed = append(p.Allowed, first)
				}
				if p.Board == b.ID {
					p.Board = p.Allowed[0]
				}
			}
		}
	// --- доступ игроков ---
	case "player.allow":
		if p := s.player(m.ID); master && p != nil && b != nil {
			if m.On {
				if !slices.Contains(p.Allowed, b.ID) {
					p.Allowed = append(p.Allowed, b.ID)
				}
			} else if len(p.Allowed) > 1 {
				p.Allowed = slices.DeleteFunc(p.Allowed, func(x string) bool { return x == b.ID })
				if p.Board == b.ID {
					p.Board = p.Allowed[0]
				}
			}
		}
	case "player.go": // принудительно переместить игрока
		if p := s.player(m.ID); master && p != nil && b != nil {
			if !slices.Contains(p.Allowed, b.ID) {
				p.Allowed = append(p.Allowed, b.ID)
			}
			p.Board = b.ID
		}
	case "player.board":
		if !master && b != nil && slices.Contains(me.Allowed, b.ID) {
			me.Board = b.ID
		}
	// --- пометки ---
	case "stroke.add":
		if can {
			if l := b.layer(m.Layer, master); l != nil && m.Stroke != nil {
				st := *m.Stroke
				if validPts(st.Pts, 1, 5000) && st.W >= 1 && st.W <= 40 && colorRe.MatchString(st.C) {
					st.ID, st.By = rid(4), cl.m.ID
					*l = append(*l, st)
				}
			}
		}
	case "stroke.set", "stroke.del":
		if can {
			if l := b.layer(m.Layer, master); l != nil {
				i := slices.IndexFunc(*l, func(x Stroke) bool { return x.ID == m.ID })
				if i >= 0 && (master || (*l)[i].By == cl.m.ID) {
					if m.Op == "stroke.del" {
						*l = slices.Delete(*l, i, i+1)
					} else if validPts(m.Pts, 1, 5000) {
						(*l)[i].Pts = m.Pts
					}
				}
			}
		}
	// --- стены ---
	case "wall.add":
		if master && b != nil && validPts(m.Pts, 2, 500) {
			b.Walls = append(b.Walls, Wall{ID: rid(4), Pts: m.Pts})
		}
	case "wall.set":
		if master && b != nil && validPts(m.Pts, 2, 500) {
			for i := range b.Walls {
				if b.Walls[i].ID == m.ID {
					b.Walls[i].Pts = m.Pts
				}
			}
		}
	case "wall.del":
		if master && b != nil {
			b.Walls = slices.DeleteFunc(b.Walls, func(w Wall) bool { return w.ID == m.ID })
		}
	// --- персонажи и токены ---
	case "char.add":
		owner, name := cl.m.ID, clip(m.Name, 40)
		if master {
			if owner = m.Owner; owner != "" && s.player(owner) == nil {
				return
			}
		}
		if name != "" {
			s.Chars = append(s.Chars, &Char{ID: rid(4), Name: name, Img: assetURL(m.Img), Owner: owner})
		}
	case "char.del":
		if c := s.char(m.ID); c != nil && (master || c.Owner == cl.m.ID) {
			s.Chars = slices.DeleteFunc(s.Chars, func(x *Char) bool { return x.ID == c.ID })
		}
	case "token.spawn":
		if c := s.char(m.Char); can && c != nil && (master || c.Owner == me.ID) {
			b.Tokens = append(b.Tokens, Token{ID: rid(4), Char: c.ID, Name: c.Name, Img: c.Img, Owner: c.Owner,
				X: clampF(m.X, 0, float64(b.W)), Y: clampF(m.Y, 0, float64(b.H))})
		}
	case "token.move":
		if can {
			if t := b.token(m.ID); t != nil && (master || t.Owner == me.ID) {
				t.X, t.Y = clampF(m.X, 0, float64(b.W)), clampF(m.Y, 0, float64(b.H))
			}
		}
	case "token.del":
		if master && b != nil {
			b.Tokens = slices.DeleteFunc(b.Tokens, func(t Token) bool { return t.ID == m.ID })
		}
	case "token.owner":
		if master && b != nil && (m.Owner == "" || s.player(m.Owner) != nil) {
			if t := b.token(m.ID); t != nil {
				t.Owner = m.Owner
			}
		}
	case "token.hide":
		if master && b != nil {
			if t := b.token(m.ID); t != nil {
				t.Hidden = m.On
			}
		}
	// --- музыка ---
	case "music.add":
		if src, n := trackSrc(m.Src), clip(m.Name, 80); src != "" && n != "" && len(s.Tracks) < 200 {
			s.Tracks = append(s.Tracks, &Track{ID: rid(4), Name: n, Src: src})
		}
	case "music.del":
		if master && s.track(m.ID) != nil {
			s.Tracks = slices.DeleteFunc(s.Tracks, func(t *Track) bool { return t.ID == m.ID })
			if s.Music.Track == m.ID {
				s.Music = Music{}
			}
		}
	case "music.play":
		id := m.ID
		if id == "" {
			id = s.Music.Track
		}
		if s.track(id) == nil {
			return
		}
		if id != s.Music.Track {
			s.Music.Track, s.Music.Pos = id, 0
		} else if s.Music.Playing {
			return
		}
		s.Music.Playing, s.Music.Since = true, time.Now().UnixMilli()
	case "music.pause":
		if s.Music.Playing {
			s.Music.Pos += float64(time.Now().UnixMilli()-s.Music.Since) / 1000
			s.Music.Playing = false
		}
	default:
		return
	}
	r.dirty()
}

// ---------- чат ----------

type ChatMsg struct {
	ID     int64  `json:"id"`
	Author string `json:"author"`
	Name   string `json:"name"`
	Text   string `json:"text"`
	Roll   bool   `json:"roll"`
	TS     int64  `json:"ts"`
}

var rollRe = regexp.MustCompile(`^/roll\s+(\d+)d(\d+)\s*(?:([<>])\s*(\d+))?$`)

func rollDice(s string) (string, string) {
	g := rollRe.FindStringSubmatch(strings.TrimSpace(s))
	if g == nil {
		return "", "Формат: /roll 6d6 или /roll 6d6>5 или /roll 6d6<2"
	}
	n, _ := strconv.Atoi(g[1])
	f, _ := strconv.Atoi(g[2])
	k, _ := strconv.Atoi(g[4])
	if n < 1 || n > 100 {
		return "", "Кубиков должно быть от 1 до 100"
	}
	if f < 2 || f > 100 {
		return "", "Граней должно быть от 2 до 100"
	}
	parts, sum, succ := make([]string, n), 0, 0
	for i := range parts {
		v, _ := rand.Int(rand.Reader, big.NewInt(int64(f)))
		d := int(v.Int64()) + 1
		parts[i] = strconv.Itoa(d)
		sum += d
		if (g[3] == ">" && d >= k) || (g[3] == "<" && d <= k) {
			succ++
		}
	}
	res := "сумма: " + strconv.Itoa(sum)
	if g[3] != "" {
		res = "успехов: " + strconv.Itoa(succ)
	}
	return fmt.Sprintf("%dd%d%s%s: [%s] → %s", n, f, g[3], g[4], strings.Join(parts, ", "), res), ""
}

func (r *Room) chat(cl *Client, text string) {
	text = strings.TrimSpace(text)
	if text == "" {
		return
	}
	if len(text) > 2000 {
		cl.push(map[string]any{"t": "err", "e": "Сообщение длиннее 2000 байт — сократите текст"})
		return
	}
	roll := false
	if strings.HasPrefix(text, "/roll") {
		out, e := rollDice(text)
		if e != "" {
			cl.push(map[string]any{"t": "err", "e": e})
			return
		}
		text, roll = out, true
	}
	m := ChatMsg{Author: cl.m.ID, Name: cl.m.Name, Text: text, Roll: roll}
	var ts time.Time
	err := db.QueryRow(context.Background(),
		`INSERT INTO messages(room_id, author, name, text, roll) VALUES($1,$2,$3,$4,$5) RETURNING id, ts`,
		r.id, m.Author, m.Name, m.Text, m.Roll).Scan(&m.ID, &ts)
	if err != nil {
		log.Println("chat:", err)
		return
	}
	m.TS = ts.UnixMilli()
	r.broadcast(map[string]any{"t": "chat", "m": m})
}

func (r *Room) chatDel(cl *Client, id int64) {
	tag, err := db.Exec(context.Background(),
		`DELETE FROM messages WHERE id=$1 AND room_id=$2 AND ($3 OR author=$4)`, id, r.id, cl.m.Master, cl.m.ID)
	if err == nil && tag.RowsAffected() > 0 {
		r.broadcast(map[string]any{"t": "chatdel", "id": id})
	}
}

func loadChat(room string) []ChatMsg {
	out := []ChatMsg{}
	rows, err := db.Query(context.Background(), `SELECT id, author, name, text, roll, ts FROM
        (SELECT * FROM messages WHERE room_id=$1 ORDER BY id DESC LIMIT 200) t ORDER BY id`, room)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var m ChatMsg
		var ts time.Time
		if rows.Scan(&m.ID, &m.Author, &m.Name, &m.Text, &m.Roll, &ts) == nil {
			m.TS = ts.UnixMilli()
			out = append(out, m)
		}
	}
	return out
}

// ---------- HTTP ----------

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(v)
}
func nameOr(s string) string {
	if s = clip(s, 32); s == "" {
		return "Безымянный"
	}
	return s
}

func apiCreate(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Name string `json:"name"`
	}
	json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&in)
	raw, _ := json.Marshal(newState())
	id, key, tok := rid(4), rid(8), rid(16)
	m := Member{ID: rid(4), Name: nameOr(in.Name), Master: true}
	if _, err := db.Exec(r.Context(), `INSERT INTO rooms(id, master_key, state) VALUES($1,$2,$3)`, id, key, raw); err != nil {
		http.Error(w, "ошибка БД", 500)
		return
	}
	if _, err := db.Exec(r.Context(), `INSERT INTO members(token, room_id, id, name, master) VALUES($1,$2,$3,$4,true)`, tok, id, m.ID, m.Name); err != nil {
		http.Error(w, "ошибка БД", 500)
		return
	}
	writeJSON(w, map[string]any{"room": id, "token": tok, "key": key})
}

func apiJoin(w http.ResponseWriter, r *http.Request) {
	var in struct{ Room, Name, Key string }
	json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&in)
	rm := getRoom(r.Context(), in.Room)
	if rm == nil {
		http.Error(w, "комната не найдена", 404)
		return
	}
	m, tok := Member{Name: nameOr(in.Name)}, rid(16)
	rm.mu.Lock()
	if in.Key != "" {
		if subtle.ConstantTimeCompare([]byte(in.Key), []byte(rm.key)) != 1 {
			rm.mu.Unlock()
			http.Error(w, "неверный мастер-ключ", 403)
			return
		}
		m.ID, m.Master = rid(4), true
	} else {
		first := rm.st.Boards[0].ID
		p := &Player{ID: rid(4), Name: m.Name, Color: palette[len(rm.st.Players)%len(palette)], Board: first, Allowed: []string{first}}
		rm.st.Players = append(rm.st.Players, p)
		m.ID = p.ID
		rm.dirty()
	}
	rm.members[tok] = m
	rm.mu.Unlock()
	if _, err := db.Exec(r.Context(), `INSERT INTO members(token, room_id, id, name, master) VALUES($1,$2,$3,$4,$5)`, tok, rm.id, m.ID, m.Name, m.Master); err != nil {
		http.Error(w, "ошибка БД", 500)
		return
	}
	writeJSON(w, map[string]any{"token": tok, "master": m.Master})
}

var okMime = map[string]bool{"image/png": true, "image/jpeg": true, "image/gif": true, "image/webp": true,
	"audio/mpeg": true, "audio/ogg": true, "audio/wav": true, "audio/webm": true, "audio/mp4": true, "audio/aac": true, "audio/flac": true}

func apiUpload(w http.ResponseWriter, r *http.Request) {
	rm := getRoom(r.Context(), r.URL.Query().Get("room"))
	if rm == nil {
		http.Error(w, "комната не найдена", 404)
		return
	}
	rm.mu.Lock()
	_, ok := rm.members[r.Header.Get("X-Token")]
	rm.mu.Unlock()
	if !ok {
		http.Error(w, "нет доступа", 401)
		return
	}
	mime := r.Header.Get("Content-Type")
	if !okMime[mime] {
		http.Error(w, "формат файла не поддерживается", 415)
		return
	}
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 25<<20))
	if err != nil {
		http.Error(w, "файл больше 25 МБ", 413)
		return
	}
	id := rid(16)
	if _, err := db.Exec(r.Context(), `INSERT INTO assets(id, room_id, mime, data) VALUES($1,$2,$3,$4)`, id, rm.id, mime, data); err != nil {
		http.Error(w, "ошибка БД", 500)
		return
	}
	writeJSON(w, map[string]string{"id": id})
}

func apiAsset(w http.ResponseWriter, r *http.Request) {
	var mime string
	var data []byte
	if db.QueryRow(r.Context(), `SELECT mime, data FROM assets WHERE id=$1`, r.PathValue("id")).Scan(&mime, &data) != nil {
		http.NotFound(w, r)
		return
	}
	h := w.Header()
	h.Set("Content-Type", mime)
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", "sandbox")
	h.Set("Cache-Control", "private, max-age=31536000, immutable")
	http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(data)) // Range нужен для <audio>
}

func wsHandler(w http.ResponseWriter, r *http.Request) {
	rm := getRoom(r.Context(), r.URL.Query().Get("room"))
	if rm == nil {
		http.Error(w, "комната не найдена", 404)
		return
	}
	rm.mu.Lock()
	m, ok := rm.members[r.URL.Query().Get("token")]
	rm.mu.Unlock()
	if !ok {
		http.Error(w, "нет доступа", 401)
		return
	}
	c, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	defer c.Close(websocket.StatusNormalClosure, "")
	c.SetReadLimit(1 << 20)
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	cl := &Client{m: m, send: make(chan []byte, 64)}
	go func() {
		for {
			select {
			case b := <-cl.send:
				wctx, wc := context.WithTimeout(ctx, 10*time.Second)
				err := c.Write(wctx, websocket.MessageText, b)
				wc()
				if err != nil {
					cancel()
					return
				}
			case <-ctx.Done():
				return
			}
		}
	}()
	rm.join(cl)
	defer rm.leave(cl)
	for {
		_, data, err := c.Read(ctx)
		if err != nil {
			return
		}
		var msg Msg
		if json.Unmarshal(data, &msg) == nil {
			rm.handle(cl, &msg)
		}
	}
}

func main() {
	var err error
	db, err = pgxpool.New(context.Background(), os.Getenv("DATABASE_URL"))
	if err != nil {
		log.Fatal(err)
	}
	if _, err = db.Exec(context.Background(), schema); err != nil {
		log.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/rooms", apiCreate)
	mux.HandleFunc("POST /api/join", apiJoin)
	mux.HandleFunc("POST /api/upload", apiUpload)
	mux.HandleFunc("GET /api/asset/{id}", apiAsset)
	mux.HandleFunc("GET /ws", wsHandler)
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/html/index.html", http.StatusFound)
	})
	mux.Handle("/", http.RedirectHandler("/html/", http.StatusFound))
	mux.Handle("/html/", http.FileServer(http.Dir("..")))
	mux.Handle("/css/", http.FileServer(http.Dir("..")))
	mux.Handle("/js/", http.FileServer(http.Dir("..")))
	mux.Handle("/assets/", http.FileServer(http.Dir("..")))
	addr := os.Getenv("PORT")
	if addr == "" {
		addr = ":5500"
	}
	log.Println("listening on", addr)
	log.Fatal(http.ListenAndServe(addr, mux))
}
