package engine

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestRollCountsSuccesses(t *testing.T) {
	out, e := Roll("/roll 3d6>4", func(int) (int, error) { return 5, nil })
	if e != "" {
		t.Fatal(e)
	}
	if out != "3d6>4: 5, 5, 5 → успехов 3" {
		t.Fatal(out)
	}
	out, e = Roll("/roll 2d6", func(int) (int, error) { return 3, nil })
	if e != "" || out != "2d6: 3, 3 → сумма 6" {
		t.Fatal(out, e)
	}
	if _, e = Roll("/roll 0d6", func(int) (int, error) { return 1, nil }); e == "" {
		t.Fatal("zero dice accepted")
	}
	if _, e = Roll("просто текст", func(int) (int, error) { return 1, nil }); e == "" {
		t.Fatal("plain text parsed as roll")
	}
}

func TestStrokeColorAndOwnership(t *testing.T) {
	st := NewState()
	board := st.Boards[0].ID
	gm := Member{ID: "gm", Master: true}
	player := Member{ID: "p1"}
	st.Players = []Player{{ID: "p1", Name: "Аня", Board: board, Allowed: []string{board}}}

	if !Apply(&st, player, Msg{Op: "stroke.add", Board: board, Layer: "notes", Stroke: &Stroke{Pts: []Pt{{1, 2}}, C: "#e11", W: 3}}) {
		t.Fatal("player stroke")
	}
	if st.Boards[0].Notes[0].C != "#ee1111" || st.Boards[0].Notes[0].By != "p1" {
		t.Fatalf("%+v", st.Boards[0].Notes[0])
	}
	own := st.Boards[0].Notes[0].ID
	if Apply(&st, player, Msg{Op: "stroke.add", Board: board, Layer: "master", Stroke: &Stroke{Pts: []Pt{{1, 2}}, C: "#112233", W: 2}}) {
		t.Fatal("player wrote master layer")
	}
	if !Apply(&st, gm, Msg{Op: "stroke.add", Board: board, Layer: "notes", Stroke: &Stroke{Pts: []Pt{{4, 5}, {6, 7}}, C: "#445566", W: 2}}) {
		t.Fatal("master stroke")
	}
	foreign := st.Boards[0].Notes[1].ID
	if Apply(&st, player, Msg{Op: "stroke.del", Board: board, Layer: "notes", ID: foreign}) {
		t.Fatal("player deleted foreign stroke")
	}
	if !Apply(&st, player, Msg{Op: "stroke.del", Board: board, Layer: "notes", ID: own}) {
		t.Fatal("player did not delete own stroke")
	}
}

func TestViewHidesMasterLayerHiddenTokensAndOtherBoards(t *testing.T) {
	st := NewState()
	b := &st.Boards[0]
	b.Notes = []Stroke{{ID: "n", Pts: []Pt{{3, 4}}, C: "#445566", W: 2, By: "p1"}}
	b.Master = []Stroke{{ID: "m", Pts: []Pt{{1, 2}}, C: "#112233", W: 2, By: "gm"}}
	b.Tokens = []Token{
		{ID: "mine", Name: "Свой", Owner: "p1", Hidden: true},
		{ID: "foe", Name: "Чужой", Owner: "p2", Hidden: true},
		{ID: "open", Name: "Явный", Owner: "p2"},
	}
	secret := NewBoard("Секрет")
	secret.Notes = []Stroke{{ID: "x", Pts: []Pt{{9, 9}}, C: "#abcdef", W: 3, By: "gm"}}
	st.Boards = append(st.Boards, secret)
	st.Players = []Player{{
		ID: "p1", Name: "Аня", Color: "#dd3333", Board: b.ID, Allowed: []string{b.ID, secret.ID},
	}}

	raw, err := json.Marshal(View(st, Member{ID: "p1", Name: "Аня"}))
	if err != nil {
		t.Fatal(err)
	}
	s := string(raw)
	for _, hidden := range []string{"#112233", "Чужой", "#abcdef"} {
		if strings.Contains(s, hidden) {
			t.Fatalf("утекло %s: %s", hidden, s)
		}
	}
	for _, shown := range []string{"#445566", "Свой", "Явный", "Секрет"} {
		if !strings.Contains(s, shown) {
			t.Fatalf("нет %s: %s", shown, s)
		}
	}
}

func TestDeleteBoardMovesPlayers(t *testing.T) {
	st := NewState()
	first := st.Boards[0].ID
	if !Apply(&st, Member{ID: "gm", Master: true}, Msg{Op: "board.add", Name: "Две"}) {
		t.Fatal("add")
	}
	second := st.Boards[1].ID
	st.Players = []Player{{ID: "p1", Name: "Аня", Board: second, Allowed: []string{second}}}
	if !Apply(&st, Member{ID: "gm", Master: true}, Msg{Op: "board.del", Board: second}) {
		t.Fatal("del")
	}
	if len(st.Boards) != 1 || st.Players[0].Board != first || st.Players[0].Allowed[0] != first {
		t.Fatalf("%+v %+v", st.Boards, st.Players)
	}
	if Apply(&st, Member{ID: "gm", Master: true}, Msg{Op: "board.del", Board: first}) {
		t.Fatal("deleted the last board")
	}
}

func TestMusicClock(t *testing.T) {
	prev := now
	t.Cleanup(func() { now = prev })
	start := time.Unix(1_000, 0)
	now = func() time.Time { return start }
	st := NewState()
	gm := Member{ID: "gm", Master: true}
	if !Apply(&st, gm, Msg{Op: "music.add", Name: "Тема", Src: "https://example.com/a.mp3"}) {
		t.Fatal("add")
	}
	id := st.Tracks[0].ID
	if !Apply(&st, gm, Msg{Op: "music.play", ID: id}) || !st.Music.Playing {
		t.Fatal("play")
	}
	if Apply(&st, gm, Msg{Op: "music.play", ID: id}) {
		t.Fatal("second play restarted the track")
	}
	now = func() time.Time { return start.Add(2500 * time.Millisecond) }
	if !Apply(&st, gm, Msg{Op: "music.pause"}) || st.Music.Playing || st.Music.Pos < 2.4 || st.Music.Pos > 2.6 {
		t.Fatalf("%+v", st.Music)
	}
}

func TestTokenStaysInsideBoard(t *testing.T) {
	st := NewState()
	b := st.Boards[0].ID
	st.Chars = []Char{{ID: "c1", Name: "Орк", Owner: "p1"}}
	st.Players = []Player{{ID: "p1", Board: b, Allowed: []string{b}}}
	Apply(&st, Member{ID: "p1"}, Msg{Op: "token.spawn", Board: b, Char: "c1", X: -50, Y: 99999})
	tok := st.Boards[0].Tokens[0]
	if tok.X != 0 || tok.Y != float64(st.Boards[0].H) {
		t.Fatalf("%+v", tok)
	}
}
