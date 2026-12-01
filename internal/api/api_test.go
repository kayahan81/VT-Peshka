package api

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"peshka/internal/engine"
	"peshka/internal/store"
)

func TestTableOverPostgres(t *testing.T) {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		t.Skip("DATABASE_URL не задан")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	db, err := store.OpenInSchema(ctx, dsn, "peshka_test")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cctx, stop := context.WithTimeout(context.Background(), 5*time.Second)
		defer stop()
		db.DropSchema(cctx)
		db.Close()
	})

	hub := engine.NewHub(db)
	t.Cleanup(hub.Close)
	srv := httptest.NewServer(New(hub, db, t.TempDir()).Handler())
	t.Cleanup(srv.Close)

	created := postJSON(t, srv.URL+"/api/rooms", map[string]string{"name": "Мастер"})
	room, token, key := created["room"].(string), created["token"].(string), created["key"].(string)

	res, err := http.Post(srv.URL+"/api/join", "application/json", strings.NewReader(`{"room":"`+room+`","name":"Лис","key":"не-тот"}`))
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != http.StatusForbidden {
		t.Fatalf("status %d: %s", res.StatusCode, body)
	}

	joined := postJSON(t, srv.URL+"/api/join", map[string]any{"room": room, "name": "Лис", "key": ""})
	if joined["master"] != false {
		t.Fatalf("%v", joined)
	}
	rec, err := db.LoadRoom(ctx, room)
	if err != nil {
		t.Fatal(err)
	}
	var stored engine.State
	if json.Unmarshal(rec.State, &stored) != nil || len(stored.Players) != 1 || stored.Players[0].Name != "Лис" {
		t.Fatalf("игрок не записан в PostgreSQL: %s", rec.State)
	}

	master := dial(t, srv.URL, room, token)
	defer master.Close(websocket.StatusNormalClosure, "")
	hello := readMsg(t, master)
	if hello["t"] != "hello" || hello["me"].(map[string]any)["master"] != true {
		t.Fatalf("hello: %v", hello)
	}
	state := readMsg(t, master)
	boards := state["s"].(map[string]any)["boards"].([]any)
	boardID := boards[0].(map[string]any)["id"].(string)

	player := dial(t, srv.URL, room, joined["token"].(string))
	defer player.Close(websocket.StatusNormalClosure, "")
	readMsg(t, player) // hello
	readMsg(t, player) // state, в нём уже есть игрок

	writeMsg(t, master, map[string]any{
		"op": "stroke.add", "board": boardID, "layer": "master",
		"stroke": map[string]any{"pts": [][]float64{{1, 2}, {3, 4}}, "c": "#112233", "w": 2},
	})
	writeMsg(t, master, map[string]any{
		"op": "stroke.add", "board": boardID, "layer": "notes",
		"stroke": map[string]any{"pts": [][]float64{{5, 6}}, "c": "#445566", "w": 3},
	})
	// Мастер получает два снимка. Игрок тоже. Берём последний снимок игрока после обоих.
	var seen map[string]any
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		seen = readMsg(t, player)
		raw, _ := json.Marshal(seen)
		if strings.Contains(string(raw), "#445566") {
			break
		}
	}
	raw, _ := json.Marshal(seen)
	if strings.Contains(string(raw), "#112233") || !strings.Contains(string(raw), "#445566") {
		t.Fatalf("вид игрока: %s", raw)
	}

	writeMsg(t, player, map[string]any{"op": "chat", "text": "/roll 1d6>0"})
	var chat map[string]any
	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		chat = readMsg(t, player)
		if chat["t"] == "chat" {
			break
		}
	}
	m := chat["m"].(map[string]any)
	if m["roll"] != true || !strings.Contains(m["text"].(string), "успехов") {
		t.Fatalf("бросок: %v", chat)
	}

	png, _ := base64.StdEncoding.DecodeString("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg==")
	req, _ := http.NewRequest(http.MethodPost, srv.URL+"/api/upload?room="+room, bytes.NewReader(png))
	req.Header.Set("Content-Type", "image/png")
	req.Header.Set("X-Token", key) // ключ мастера — не токен сессии
	res, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusUnauthorized {
		t.Fatalf("ключ вместо токена: %d", res.StatusCode)
	}
	req, _ = http.NewRequest(http.MethodPost, srv.URL+"/api/upload?room="+room, bytes.NewReader(png))
	req.Header.Set("Content-Type", "image/png")
	req.Header.Set("X-Token", token)
	res, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	up := decode(t, res)
	got, err := http.Get(srv.URL + "/api/asset/" + up["id"].(string))
	if err != nil {
		t.Fatal(err)
	}
	defer got.Body.Close()
	data, _ := io.ReadAll(got.Body)
	if got.StatusCode != 200 || !bytes.Equal(data, png) || got.Header.Get("Content-Type") != "image/png" {
		t.Fatalf("asset %d %s %d bytes", got.StatusCode, got.Header.Get("Content-Type"), len(data))
	}

	noredirect := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	root, err := noredirect.Get(srv.URL + "/")
	if err != nil {
		t.Fatal(err)
	}
	root.Body.Close()
	if root.StatusCode != http.StatusFound || root.Header.Get("Location") != "/html/index.html" {
		t.Fatalf("redirect %d %s", root.StatusCode, root.Header.Get("Location"))
	}
}

func postJSON(t *testing.T, url string, body any) map[string]any {
	t.Helper()
	raw, _ := json.Marshal(body)
	res, err := http.Post(url, "application/json", bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		b, _ := io.ReadAll(res.Body)
		t.Fatalf("%s: %d %s", url, res.StatusCode, b)
	}
	return decode(t, res)
}

func decode(t *testing.T, res *http.Response) map[string]any {
	t.Helper()
	var out map[string]any
	if err := json.NewDecoder(res.Body).Decode(&out); err != nil {
		t.Fatal(err)
	}
	return out
}

func dial(t *testing.T, httpURL, room, token string) *websocket.Conn {
	t.Helper()
	wsURL := "ws" + strings.TrimPrefix(httpURL, "http") + "/ws?room=" + room + "&token=" + token
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, _, err := websocket.Dial(ctx, wsURL, nil)
	if err != nil {
		t.Fatal(err)
	}
	return conn
}

func readMsg(t *testing.T, conn *websocket.Conn) map[string]any {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, data, err := conn.Read(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var msg map[string]any
	if err := json.Unmarshal(data, &msg); err != nil {
		t.Fatal(err)
	}
	return msg
}

func writeMsg(t *testing.T, conn *websocket.Conn, v any) {
	t.Helper()
	raw, _ := json.Marshal(v)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := conn.Write(ctx, websocket.MessageText, raw); err != nil {
		t.Fatal(err)
	}
}
