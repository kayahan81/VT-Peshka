package api

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log"
	"mime"
	"net/http"
	"strings"
	"time"

	"github.com/coder/websocket"

	"peshka/internal/engine"
	"peshka/internal/store"
)

const maxAsset = 25 << 20

var allowedMime = map[string]bool{
	"image/png": true, "image/jpeg": true, "image/gif": true, "image/webp": true,
	"audio/mpeg": true, "audio/ogg": true, "audio/wav": true, "audio/webm": true,
	"audio/mp4": true, "audio/aac": true, "audio/flac": true,
}

// Server отдаёт REST, вебсокет и статику фронтенда.
type Server struct {
	hub *engine.Hub
	db  *store.Store
	web string
}

func New(hub *engine.Hub, db *store.Store, web string) *Server {
	return &Server{hub: hub, db: db, web: web}
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/rooms", s.createRoom)
	mux.HandleFunc("POST /api/join", s.joinRoom)
	mux.HandleFunc("POST /api/upload", s.upload)
	mux.HandleFunc("GET /api/asset/{id}", s.asset)
	mux.HandleFunc("GET /ws", s.ws)
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/html/index.html", http.StatusFound)
	})
	mux.Handle("GET /", http.FileServer(http.Dir(s.web)))
	return mux
}

func (s *Server) createRoom(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Name string `json:"name"`
	}
	if !readJSON(w, r, 1<<12, &in) {
		return
	}
	id, token, key, err := s.hub.Create(r.Context(), in.Name)
	if err != nil {
		log.Println("создание комнаты:", err)
		http.Error(w, "ошибка БД", http.StatusInternalServerError)
		return
	}
	writeJSON(w, map[string]string{"room": id, "token": token, "key": key})
}

func (s *Server) joinRoom(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Room string `json:"room"`
		Name string `json:"name"`
		Key  string `json:"key"`
	}
	if !readJSON(w, r, 1<<12, &in) {
		return
	}
	rm, err := s.hub.Get(r.Context(), in.Room)
	if errors.Is(err, engine.ErrNotFound) {
		http.Error(w, "комната не найдена", http.StatusNotFound)
		return
	}
	if err != nil {
		log.Println("вход:", err)
		http.Error(w, "ошибка БД", http.StatusInternalServerError)
		return
	}
	token, master, err := rm.Join(r.Context(), in.Name, strings.TrimSpace(in.Key))
	if errors.Is(err, engine.ErrBadKey) {
		http.Error(w, "неверный мастер-ключ", http.StatusForbidden)
		return
	}
	if err != nil {
		log.Println("вход:", err)
		http.Error(w, "ошибка БД", http.StatusInternalServerError)
		return
	}
	writeJSON(w, map[string]any{"token": token, "master": master})
}

func (s *Server) upload(w http.ResponseWriter, r *http.Request) {
	rm, err := s.hub.Get(r.Context(), r.URL.Query().Get("room"))
	if errors.Is(err, engine.ErrNotFound) {
		http.Error(w, "комната не найдена", http.StatusNotFound)
		return
	}
	if err != nil {
		log.Println("загрузка:", err)
		http.Error(w, "ошибка БД", http.StatusInternalServerError)
		return
	}
	_, ok, err := rm.Bind(r.Context(), r.Header.Get("X-Token"))
	if err != nil {
		http.Error(w, "комната недоступна", http.StatusServiceUnavailable)
		return
	}
	if !ok {
		http.Error(w, "нет доступа", http.StatusUnauthorized)
		return
	}
	kind := canonicalMime(r.Header.Get("Content-Type"))
	if !allowedMime[kind] {
		http.Error(w, "формат файла не поддерживается", http.StatusUnsupportedMediaType)
		return
	}
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxAsset))
	if err != nil {
		var too *http.MaxBytesError
		if errors.As(err, &too) {
			http.Error(w, "файл больше 25 МБ", http.StatusRequestEntityTooLarge)
			return
		}
		http.Error(w, "не удалось прочитать файл", http.StatusBadRequest)
		return
	}
	if !bodyMatches(kind, data) {
		http.Error(w, "содержимое не совпадает с типом файла", http.StatusUnsupportedMediaType)
		return
	}
	id := assetID()
	if err := s.db.SaveAsset(r.Context(), id, rm.ID, kind, data); err != nil {
		log.Println("загрузка:", err)
		http.Error(w, "ошибка БД", http.StatusInternalServerError)
		return
	}
	writeJSON(w, map[string]string{"id": id})
}

func (s *Server) asset(w http.ResponseWriter, r *http.Request) {
	a, err := s.db.LoadAsset(r.Context(), r.PathValue("id"))
	if errors.Is(err, store.ErrNotFound) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		log.Println("файл:", err)
		http.Error(w, "ошибка БД", http.StatusInternalServerError)
		return
	}
	h := w.Header()
	h.Set("Content-Type", a.Mime)
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", "sandbox")
	h.Set("Cache-Control", "private, max-age=31536000, immutable")
	http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(a.Data))
}

func (s *Server) ws(w http.ResponseWriter, r *http.Request) {
	rm, err := s.hub.Get(r.Context(), r.URL.Query().Get("room"))
	if errors.Is(err, engine.ErrNotFound) {
		http.Error(w, "комната не найдена", http.StatusNotFound)
		return
	}
	if err != nil {
		log.Println("сокет:", err)
		http.Error(w, "ошибка БД", http.StatusInternalServerError)
		return
	}
	member, ok, err := rm.Bind(r.Context(), r.URL.Query().Get("token"))
	if err != nil {
		http.Error(w, "комната недоступна", http.StatusServiceUnavailable)
		return
	}
	if !ok {
		http.Error(w, "нет доступа", http.StatusUnauthorized)
		return
	}
	// Доступ даёт токен, не кука, поэтому Origin не проверяем.
	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
	if err != nil {
		return
	}
	defer conn.Close(websocket.StatusNormalClosure, "")
	conn.SetReadLimit(1 << 20)

	ctx, cancel := context.WithCancel(r.Context())
	cl := engine.NewClient(member)
	if err := rm.Attach(ctx, cl); err != nil {
		cancel()
		return
	}
	defer func() {
		cctx, stop := context.WithTimeout(context.Background(), 3*time.Second)
		defer stop()
		rm.Detach(cctx, cl)
	}()
	defer cancel()
	go writePump(ctx, conn, cl, cancel)
	for {
		_, data, err := conn.Read(ctx)
		if err != nil {
			return
		}
		var msg engine.Msg
		if json.Unmarshal(data, &msg) != nil {
			continue
		}
		if err := rm.Handle(ctx, cl, msg); err != nil {
			return
		}
	}
}

func writePump(ctx context.Context, conn *websocket.Conn, cl *engine.Client, cancel context.CancelFunc) {
	ping := time.NewTicker(30 * time.Second)
	defer ping.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ping.C:
			pctx, stop := context.WithTimeout(ctx, 5*time.Second)
			err := conn.Ping(pctx)
			stop()
			if err != nil {
				cancel()
				return
			}
		case b := <-cl.Out():
			wctx, stop := context.WithTimeout(ctx, 10*time.Second)
			err := conn.Write(wctx, websocket.MessageText, b)
			stop()
			if err != nil {
				cancel()
				return
			}
		}
	}
}

func readJSON(w http.ResponseWriter, r *http.Request, n int64, dst any) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, n))
	if err := dec.Decode(dst); err != nil {
		http.Error(w, "некорректный запрос", http.StatusBadRequest)
		return false
	}
	return true
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	json.NewEncoder(w).Encode(v)
}

func canonicalMime(h string) string {
	mt, _, err := mime.ParseMediaType(h)
	if err != nil {
		mt = strings.TrimSpace(strings.Split(h, ";")[0])
	}
	mt = strings.ToLower(mt)
	switch mt {
	case "image/jpg":
		return "image/jpeg"
	case "audio/mp3":
		return "audio/mpeg"
	default:
		return mt
	}
}

func bodyMatches(kind string, data []byte) bool {
	if len(data) < 12 {
		return false
	}
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) > 0 && trimmed[0] == '<' {
		return false
	}
	switch kind {
	case "image/png":
		return bytes.HasPrefix(data, []byte{0x89, 'P', 'N', 'G'})
	case "image/jpeg":
		return bytes.HasPrefix(data, []byte{0xff, 0xd8, 0xff})
	case "image/gif":
		return bytes.HasPrefix(data, []byte("GIF8"))
	case "image/webp":
		return bytes.HasPrefix(data, []byte("RIFF")) && bytes.Contains(data[:16], []byte("WEBP"))
	default:
		return true
	}
}

func assetID() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}
