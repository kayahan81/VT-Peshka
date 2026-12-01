package engine

import (
	"context"
	"encoding/json"
	"errors"
	"sync"

	"peshka/internal/store"
)

// Hub держит комнаты процесса. После перезапуска стол поднимается из PostgreSQL.
type Hub struct {
	db    *store.Store
	mu    sync.Mutex
	rooms map[string]*Room
}

func NewHub(db *store.Store) *Hub {
	return &Hub{db: db, rooms: map[string]*Room{}}
}

func (h *Hub) Create(ctx context.Context, name string) (roomID, token, key string, err error) {
	for range 3 {
		roomID, token, key = newID(4), newID(16), newID(8)
		raw, mErr := json.Marshal(NewState())
		if mErr != nil {
			return "", "", "", mErr
		}
		m := Member{ID: newID(4), Name: cleanName(name, 32), Master: true}
		err = h.db.CreateRoom(ctx, roomID, key, raw, token, m.ID, m.Name)
		if err == nil {
			return roomID, token, key, nil
		}
		if !errors.Is(err, store.ErrConflict) {
			return "", "", "", err
		}
	}
	return "", "", "", err
}

func (h *Hub) Get(ctx context.Context, id string) (*Room, error) {
	if !ValidRoomID(id) {
		return nil, ErrNotFound
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if rm := h.rooms[id]; rm != nil {
		return rm, nil
	}
	rec, err := h.db.LoadRoom(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	var st State
	if json.Unmarshal(rec.State, &st) != nil {
		return nil, ErrNotFound
	}
	members := make(map[string]Member, len(rec.Members))
	for _, m := range rec.Members {
		members[m.Token] = Member{ID: m.ID, Name: m.Name, Master: m.Master}
	}
	rm := newRoom(id, rec.Key, st, members, h.db)
	h.rooms[id] = rm
	return rm, nil
}

func (h *Hub) Close() {
	h.mu.Lock()
	rooms := h.rooms
	h.rooms = map[string]*Room{}
	h.mu.Unlock()
	for _, rm := range rooms {
		rm.Stop()
	}
}
