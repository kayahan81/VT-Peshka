package engine

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"math"
	"net/url"
	"regexp"
	"strings"
	"unicode/utf8"
)

// State — снимок стола, который уходит клиенту в сообщении {"t":"state","s":...}.
// Имена полей совпадают с тем, что читает js/main.js.
type State struct {
	Boards  []Board  `json:"boards"`
	Players []Player `json:"players"`
	Chars   []Char   `json:"chars"`
	Tracks  []Track  `json:"tracks"`
	Music   Music    `json:"music"`
}

type Board struct {
	ID     string   `json:"id"`
	Name   string   `json:"name"`
	Cell   int      `json:"cell"`
	W      int      `json:"w"`
	H      int      `json:"h"`
	Img    string   `json:"img,omitempty"`
	Notes  []Stroke `json:"notes"`
	Master []Stroke `json:"master"`
	Walls  []Wall   `json:"walls"`
	Tokens []Token  `json:"tokens"`
}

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
	Char   string  `json:"char,omitempty"`
	Name   string  `json:"name"`
	Img    string  `json:"img,omitempty"`
	X      float64 `json:"x"`
	Y      float64 `json:"y"`
	Owner  string  `json:"owner"`
	Hidden bool    `json:"hidden"`
}

type Char struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Img   string `json:"img,omitempty"`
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

// Music синхронизирует плеер: клиент считает позицию как pos + (now-since)/1000, пока playing.
type Music struct {
	Track   string  `json:"track"`
	Playing bool    `json:"playing"`
	Pos     float64 `json:"pos"`
	Since   int64   `json:"since"`
}

type Pt [2]float64

// Member — кто сидит в сокете. Мастер не обязан быть в списке players.
type Member struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Master bool   `json:"master"`
}

type ChatMessage struct {
	ID     int64  `json:"id"`
	Author string `json:"author"`
	Name   string `json:"name"`
	Text   string `json:"text"`
	Roll   bool   `json:"roll"`
	TS     int64  `json:"ts"`
}

// Msg — одно клиентское сообщение вебсокета. Числовые размеры приходят как JSON-числа.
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
	Cell   float64 `json:"cell"`
	W      float64 `json:"w"`
	H      float64 `json:"h"`
	On     bool    `json:"on"`
}

var palette = []string{
	"#dd3333", "#2277aa", "#229966", "#cc8800",
	"#9922cc", "#00aaaa", "#aa5522", "#666688",
}

var (
	color6 = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)
	color3 = regexp.MustCompile(`^#[0-9a-fA-F]{3}$`)
	roomID = regexp.MustCompile(`^[0-9a-f]{8}$`)
)

func NewState() State {
	return State{
		Boards:  []Board{NewBoard("Доска 1")},
		Players: []Player{},
		Chars:   []Char{},
		Tracks:  []Track{},
	}
}

func NewBoard(name string) Board {
	return Board{
		ID:     newID(4),
		Name:   name,
		Cell:   50,
		W:      2000,
		H:      1500,
		Notes:  []Stroke{},
		Master: []Stroke{},
		Walls:  []Wall{},
		Tokens: []Token{},
	}
}

// Normalize заполняет пустые списки, чтобы клиентский forEach не падал на null.
func Normalize(st *State) {
	if st.Players == nil {
		st.Players = []Player{}
	}
	if st.Chars == nil {
		st.Chars = []Char{}
	}
	if st.Tracks == nil {
		st.Tracks = []Track{}
	}
	if len(st.Boards) == 0 {
		st.Boards = []Board{NewBoard("Доска 1")}
	}
	for i := range st.Boards {
		b := &st.Boards[i]
		if b.Notes == nil {
			b.Notes = []Stroke{}
		}
		if b.Master == nil {
			b.Master = []Stroke{}
		}
		if b.Walls == nil {
			b.Walls = []Wall{}
		}
		if b.Tokens == nil {
			b.Tokens = []Token{}
		}
		if b.Cell <= 0 {
			b.Cell = 50
		}
		if b.W <= 0 {
			b.W = 2000
		}
		if b.H <= 0 {
			b.H = 1500
		}
	}
	for i := range st.Players {
		if st.Players[i].Allowed == nil {
			st.Players[i].Allowed = []string{}
		}
	}
}

func ValidRoomID(id string) bool { return roomID.MatchString(id) }

func newID(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}

func clip(s string, n int) string {
	s = strings.TrimSpace(s)
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	r := []rune(s)
	return string(r[:n])
}

func cleanName(s string, n int) string {
	if s = clip(s, n); s == "" {
		return "Безымянный"
	}
	return s
}

func canonColor(s string) (string, bool) {
	if color6.MatchString(s) {
		return strings.ToLower(s), true
	}
	if color3.MatchString(s) {
		var b strings.Builder
		b.Grow(7)
		b.WriteByte('#')
		for _, ch := range s[1:] {
			b.WriteRune(ch)
			b.WriteRune(ch)
		}
		return strings.ToLower(b.String()), true
	}
	return "", false
}

func assetPath(s string) (string, bool) {
	const prefix = "/api/asset/"
	if !strings.HasPrefix(s, prefix) {
		return "", false
	}
	id := s[len(prefix):]
	if len(id) < 8 || len(id) > 64 {
		return "", false
	}
	if _, err := hex.DecodeString(id); err != nil {
		return "", false
	}
	return prefix + strings.ToLower(id), true
}

func trackSrc(s string) (string, bool) {
	if p, ok := assetPath(s); ok {
		return p, true
	}
	if s == "" || len(s) > 500 || strings.ContainsAny(s, " \t\r\n") {
		return "", false
	}
	u, err := url.Parse(s)
	if err != nil || u.Host == "" || u.User != nil {
		return "", false
	}
	if u.Scheme != "https" && u.Scheme != "http" {
		return "", false
	}
	return s, true
}

func validPts(pts []Pt, lo, hi int) bool {
	if len(pts) < lo || len(pts) > hi {
		return false
	}
	for _, p := range pts {
		if math.IsNaN(p[0]) || math.IsNaN(p[1]) || math.IsInf(p[0], 0) || math.IsInf(p[1], 0) {
			return false
		}
		if p[0] < -1e6 || p[0] > 1e6 || p[1] < -1e6 || p[1] > 1e6 {
			return false
		}
	}
	return true
}

func copyPts(pts []Pt) []Pt {
	return append([]Pt(nil), pts...)
}

func findPlayer(st *State, id string) *Player {
	for i := range st.Players {
		if st.Players[i].ID == id {
			return &st.Players[i]
		}
	}
	return nil
}

func findBoard(st *State, id string) *Board {
	for i := range st.Boards {
		if st.Boards[i].ID == id {
			return &st.Boards[i]
		}
	}
	return nil
}

func findChar(st *State, id string) *Char {
	for i := range st.Chars {
		if st.Chars[i].ID == id {
			return &st.Chars[i]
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

func marshal(v any) []byte {
	b, err := json.Marshal(v)
	if err != nil {
		return nil
	}
	return b
}
