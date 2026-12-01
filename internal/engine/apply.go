package engine

import (
	"math"
	"slices"
	"time"
)

// now подменяется только в тестах.
var now = time.Now

const (
	maxStrokes = 5000
	maxWalls   = 300
	maxTokens  = 400
	maxChars   = 400
	maxTracks  = 200
)

// Apply меняет стол по сообщению клиента.
// false значит «состояние не изменилось»: снимок рассылать не нужно.
func Apply(st *State, actor Member, msg Msg) bool {
	Normalize(st)
	me := findPlayer(st, actor.ID)
	if !actor.Master && me == nil {
		return false
	}
	switch msg.Op {
	case "board.add":
		return addBoard(st, actor, msg)
	case "board.rename":
		return renameBoard(st, actor, msg)
	case "board.set":
		return resizeBoard(st, actor, msg)
	case "board.del":
		return deleteBoard(st, actor, msg)
	case "player.allow":
		return allowBoard(st, actor, msg)
	case "player.go":
		return sendPlayer(st, actor, msg)
	case "player.board":
		return chooseBoard(st, me, actor, msg)
	case "stroke.add":
		return addStroke(st, actor, me, msg)
	case "stroke.set", "stroke.del":
		return editStroke(st, actor, me, msg)
	case "wall.add":
		return addWall(st, actor, msg)
	case "wall.set":
		return moveWall(st, actor, msg)
	case "wall.del":
		return deleteWall(st, actor, msg)
	case "char.add":
		return addChar(st, actor, msg)
	case "char.del":
		return deleteChar(st, actor, msg)
	case "token.spawn":
		return spawnToken(st, actor, me, msg)
	case "token.move":
		return moveToken(st, actor, me, msg)
	case "token.del":
		return deleteToken(st, actor, msg)
	case "token.owner":
		return setTokenOwner(st, actor, msg)
	case "token.hide":
		return hideToken(st, actor, msg)
	case "music.add":
		return addTrack(st, msg)
	case "music.del":
		return deleteTrack(st, actor, msg)
	case "music.play":
		return playMusic(st, msg)
	case "music.pause":
		return pauseMusic(st)
	default:
		return false
	}
}

func canTouch(master bool, me *Player, b *Board) bool {
	if b == nil {
		return false
	}
	if master {
		return true
	}
	return me != nil && me.Board == b.ID
}

func strokes(b *Board, layer string, master bool) *[]Stroke {
	switch layer {
	case "notes":
		return &b.Notes
	case "master":
		if master {
			return &b.Master
		}
	}
	return nil
}

func addBoard(st *State, actor Member, msg Msg) bool {
	if !actor.Master {
		return false
	}
	name := clip(msg.Name, 60)
	if name == "" {
		name = "Доска " + itoa(len(st.Boards)+1)
	}
	st.Boards = append(st.Boards, NewBoard(name))
	return true
}

func renameBoard(st *State, actor Member, msg Msg) bool {
	b := findBoard(st, msg.Board)
	name := clip(msg.Name, 60)
	if !actor.Master || b == nil || name == "" || b.Name == name {
		return false
	}
	b.Name = name
	return true
}

func resizeBoard(st *State, actor Member, msg Msg) bool {
	b := findBoard(st, msg.Board)
	if !actor.Master || b == nil {
		return false
	}
	img := ""
	if msg.Img != "" {
		var ok bool
		img, ok = assetPath(msg.Img)
		if !ok {
			return false
		}
	}
	b.Cell = clampInt(int(math.Round(msg.Cell)), 10, 500)
	b.W = clampInt(int(math.Round(msg.W)), 100, 20000)
	b.H = clampInt(int(math.Round(msg.H)), 100, 20000)
	b.Img = img
	return true
}

func deleteBoard(st *State, actor Member, msg Msg) bool {
	b := findBoard(st, msg.Board)
	if !actor.Master || b == nil || len(st.Boards) < 2 {
		return false
	}
	id := b.ID
	st.Boards = slices.DeleteFunc(st.Boards, func(x Board) bool { return x.ID == id })
	for i := range st.Players {
		p := &st.Players[i]
		p.Allowed = slices.DeleteFunc(p.Allowed, func(x string) bool { return x == id })
		if p.Allowed == nil {
			p.Allowed = []string{}
		}
		if p.Board != id {
			continue
		}
		// Не подставлять первую оставшуюся доску: она может быть секретной.
		if len(p.Allowed) > 0 {
			p.Board = p.Allowed[0]
		} else {
			p.Board = ""
		}
	}
	return true
}

func allowBoard(st *State, actor Member, msg Msg) bool {
	p := findPlayer(st, msg.ID)
	b := findBoard(st, msg.Board)
	if !actor.Master || p == nil || b == nil {
		return false
	}
	has := slices.Contains(p.Allowed, b.ID)
	if msg.On {
		if has {
			return false
		}
		p.Allowed = append(p.Allowed, b.ID)
		return true
	}
	if !has || len(p.Allowed) <= 1 {
		return false
	}
	p.Allowed = slices.DeleteFunc(p.Allowed, func(x string) bool { return x == b.ID })
	if p.Board == b.ID {
		p.Board = p.Allowed[0]
	}
	return true
}

func sendPlayer(st *State, actor Member, msg Msg) bool {
	p := findPlayer(st, msg.ID)
	b := findBoard(st, msg.Board)
	if !actor.Master || p == nil || b == nil {
		return false
	}
	changed := false
	if !slices.Contains(p.Allowed, b.ID) {
		p.Allowed = append(p.Allowed, b.ID)
		changed = true
	}
	if p.Board != b.ID {
		p.Board = b.ID
		changed = true
	}
	return changed
}

func chooseBoard(st *State, me *Player, actor Member, msg Msg) bool {
	b := findBoard(st, msg.Board)
	if actor.Master || me == nil || b == nil || !slices.Contains(me.Allowed, b.ID) || me.Board == b.ID {
		return false
	}
	me.Board = b.ID
	return true
}

func addStroke(st *State, actor Member, me *Player, msg Msg) bool {
	b := findBoard(st, msg.Board)
	if !canTouch(actor.Master, me, b) || msg.Stroke == nil {
		return false
	}
	layer := strokes(b, msg.Layer, actor.Master)
	if layer == nil || len(*layer) >= maxStrokes {
		return false
	}
	color, ok := canonColor(msg.Stroke.C)
	if !ok || !validPts(msg.Stroke.Pts, 1, maxStrokes) || msg.Stroke.W < 1 || msg.Stroke.W > 40 {
		return false
	}
	*layer = append(*layer, Stroke{
		ID:  newID(4),
		Pts: copyPts(msg.Stroke.Pts),
		C:   color,
		W:   msg.Stroke.W,
		By:  actor.ID,
	})
	return true
}

func editStroke(st *State, actor Member, me *Player, msg Msg) bool {
	b := findBoard(st, msg.Board)
	if !canTouch(actor.Master, me, b) || msg.ID == "" {
		return false
	}
	layer := strokes(b, msg.Layer, actor.Master)
	if layer == nil {
		return false
	}
	i := slices.IndexFunc(*layer, func(s Stroke) bool { return s.ID == msg.ID })
	if i < 0 {
		return false
	}
	if !actor.Master && (*layer)[i].By != actor.ID {
		return false
	}
	if msg.Op == "stroke.del" {
		*layer = slices.Delete(*layer, i, i+1)
		return true
	}
	if !validPts(msg.Pts, 1, maxStrokes) {
		return false
	}
	(*layer)[i].Pts = copyPts(msg.Pts)
	return true
}

func addWall(st *State, actor Member, msg Msg) bool {
	b := findBoard(st, msg.Board)
	if !actor.Master || b == nil || len(b.Walls) >= maxWalls || !validPts(msg.Pts, 2, 500) {
		return false
	}
	b.Walls = append(b.Walls, Wall{ID: newID(4), Pts: copyPts(msg.Pts)})
	return true
}

func moveWall(st *State, actor Member, msg Msg) bool {
	b := findBoard(st, msg.Board)
	if !actor.Master || b == nil || msg.ID == "" || !validPts(msg.Pts, 2, 500) {
		return false
	}
	for i := range b.Walls {
		if b.Walls[i].ID == msg.ID {
			b.Walls[i].Pts = copyPts(msg.Pts)
			return true
		}
	}
	return false
}

func deleteWall(st *State, actor Member, msg Msg) bool {
	b := findBoard(st, msg.Board)
	if !actor.Master || b == nil || msg.ID == "" {
		return false
	}
	next := slices.DeleteFunc(b.Walls, func(w Wall) bool { return w.ID == msg.ID })
	if len(next) == len(b.Walls) {
		return false
	}
	b.Walls = next
	return true
}

func addChar(st *State, actor Member, msg Msg) bool {
	if len(st.Chars) >= maxChars {
		return false
	}
	owner := actor.ID
	if actor.Master {
		owner = msg.Owner
		if owner != "" && findPlayer(st, owner) == nil {
			return false
		}
	}
	name := clip(msg.Name, 40)
	if name == "" {
		return false
	}
	img := ""
	if msg.Img != "" {
		var ok bool
		img, ok = assetPath(msg.Img)
		if !ok {
			return false
		}
	}
	st.Chars = append(st.Chars, Char{ID: newID(4), Name: name, Img: img, Owner: owner})
	return true
}

func deleteChar(st *State, actor Member, msg Msg) bool {
	ch := findChar(st, msg.ID)
	if ch == nil || msg.ID == "" || (!actor.Master && ch.Owner != actor.ID) {
		return false
	}
	id := ch.ID
	st.Chars = slices.DeleteFunc(st.Chars, func(c Char) bool { return c.ID == id })
	return true
}

func spawnToken(st *State, actor Member, me *Player, msg Msg) bool {
	b := findBoard(st, msg.Board)
	ch := findChar(st, msg.Char)
	if !canTouch(actor.Master, me, b) || ch == nil || len(b.Tokens) >= maxTokens {
		return false
	}
	if !actor.Master && ch.Owner != me.ID {
		return false
	}
	b.Tokens = append(b.Tokens, Token{
		ID:    newID(4),
		Char:  ch.ID,
		Name:  ch.Name,
		Img:   ch.Img,
		Owner: ch.Owner,
		X:     clamp(msg.X, 0, float64(b.W)),
		Y:     clamp(msg.Y, 0, float64(b.H)),
	})
	return true
}

func moveToken(st *State, actor Member, me *Player, msg Msg) bool {
	b := findBoard(st, msg.Board)
	if !canTouch(actor.Master, me, b) || msg.ID == "" {
		return false
	}
	t := b.token(msg.ID)
	if t == nil || (!actor.Master && t.Owner != me.ID) {
		return false
	}
	t.X = clamp(msg.X, 0, float64(b.W))
	t.Y = clamp(msg.Y, 0, float64(b.H))
	return true
}

func deleteToken(st *State, actor Member, msg Msg) bool {
	b := findBoard(st, msg.Board)
	if !actor.Master || b == nil || msg.ID == "" {
		return false
	}
	next := slices.DeleteFunc(b.Tokens, func(t Token) bool { return t.ID == msg.ID })
	if len(next) == len(b.Tokens) {
		return false
	}
	b.Tokens = next
	return true
}

func setTokenOwner(st *State, actor Member, msg Msg) bool {
	b := findBoard(st, msg.Board)
	if !actor.Master || b == nil || msg.ID == "" {
		return false
	}
	if msg.Owner != "" && findPlayer(st, msg.Owner) == nil {
		return false
	}
	t := b.token(msg.ID)
	if t == nil || t.Owner == msg.Owner {
		return false
	}
	t.Owner = msg.Owner
	return true
}

func hideToken(st *State, actor Member, msg Msg) bool {
	b := findBoard(st, msg.Board)
	if !actor.Master || b == nil || msg.ID == "" {
		return false
	}
	t := b.token(msg.ID)
	if t == nil || t.Hidden == msg.On {
		return false
	}
	t.Hidden = msg.On
	return true
}

func addTrack(st *State, msg Msg) bool {
	if len(st.Tracks) >= maxTracks {
		return false
	}
	src, ok := trackSrc(msg.Src)
	name := clip(msg.Name, 80)
	if !ok || name == "" {
		return false
	}
	st.Tracks = append(st.Tracks, Track{ID: newID(4), Name: name, Src: src})
	return true
}

func deleteTrack(st *State, actor Member, msg Msg) bool {
	if !actor.Master || msg.ID == "" {
		return false
	}
	next := slices.DeleteFunc(st.Tracks, func(t Track) bool { return t.ID == msg.ID })
	if len(next) == len(st.Tracks) {
		return false
	}
	st.Tracks = next
	if st.Music.Track == msg.ID {
		st.Music = Music{}
	}
	return true
}

func playMusic(st *State, msg Msg) bool {
	id := msg.ID
	if id == "" {
		id = st.Music.Track
	}
	found := false
	for _, t := range st.Tracks {
		if t.ID == id {
			found = true
			break
		}
	}
	if !found {
		return false
	}
	if id != st.Music.Track {
		st.Music.Track = id
		st.Music.Pos = 0
	} else if st.Music.Playing {
		return false
	}
	st.Music.Playing = true
	st.Music.Since = now().UnixMilli()
	return true
}

func pauseMusic(st *State) bool {
	if !st.Music.Playing {
		return false
	}
	elapsed := now().UnixMilli() - st.Music.Since
	if elapsed < 0 {
		elapsed = 0
	}
	st.Music.Pos += float64(elapsed) / 1000
	st.Music.Playing = false
	return true
}

func clamp(v, lo, hi float64) float64 {
	if math.IsNaN(v) {
		return lo
	}
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func clampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b [12]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	return string(b[i:])
}
