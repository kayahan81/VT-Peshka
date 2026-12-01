package store

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

var ErrNotFound = errors.New("не найдено")
var ErrConflict = errors.New("конфликт")

// Таблицы создаются по одной: расширенный протокол pgx не принимает несколько команд сразу.
var schemaSQL = []string{
	`CREATE TABLE IF NOT EXISTS rooms (
		id text PRIMARY KEY,
		master_key text NOT NULL,
		state jsonb NOT NULL,
		updated_at timestamptz NOT NULL DEFAULT now()
	)`,
	`CREATE TABLE IF NOT EXISTS members (
		token text PRIMARY KEY,
		room_id text NOT NULL REFERENCES rooms(id) ON DELETE CASCADE,
		user_id text NOT NULL,
		name text NOT NULL,
		master boolean NOT NULL
	)`,
	`CREATE TABLE IF NOT EXISTS messages (
		id bigserial PRIMARY KEY,
		room_id text NOT NULL REFERENCES rooms(id) ON DELETE CASCADE,
		author text NOT NULL,
		name text NOT NULL,
		text text NOT NULL,
		roll boolean NOT NULL DEFAULT false,
		ts timestamptz NOT NULL DEFAULT now()
	)`,
	`CREATE INDEX IF NOT EXISTS messages_room ON messages(room_id, id)`,
	`CREATE TABLE IF NOT EXISTS assets (
		id text PRIMARY KEY,
		room_id text NOT NULL REFERENCES rooms(id) ON DELETE CASCADE,
		mime text NOT NULL,
		data bytea NOT NULL
	)`,
}

type Store struct {
	pool   *pgxpool.Pool
	schema string
}

type MemberRow struct {
	Token  string
	ID     string
	Name   string
	Master bool
}

type RoomRec struct {
	Key     string
	State   []byte
	Members []MemberRow
}

type Message struct {
	ID     int64
	Author string
	Name   string
	Text   string
	Roll   bool
	TS     int64
}

type Asset struct {
	Mime string
	Data []byte
}

func Open(ctx context.Context, dsn string) (*Store, error) {
	return open(ctx, dsn, "")
}

// OpenInSchema поднимает таблицы в отдельной схеме, чтобы тесты не трогали public.
func OpenInSchema(ctx context.Context, dsn, schema string) (*Store, error) {
	if !regexp.MustCompile(`^[a-z][a-z0-9_]{0,30}$`).MatchString(schema) {
		return nil, fmt.Errorf("некорректная схема %q", schema)
	}
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		return nil, err
	}
	ident := pgx.Identifier{schema}.Sanitize()
	_, err = conn.Exec(ctx, "CREATE SCHEMA IF NOT EXISTS "+ident)
	conn.Close(ctx)
	if err != nil {
		return nil, err
	}
	return open(ctx, dsn, schema)
}

func open(ctx context.Context, dsn, schema string) (*Store, error) {
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		return nil, fmt.Errorf("строка подключения: %w", err)
	}
	cfg.MaxConns = 8
	if schema != "" {
		ident := pgx.Identifier{schema}.Sanitize()
		cfg.AfterConnect = func(ctx context.Context, conn *pgx.Conn) error {
			_, err := conn.Exec(ctx, "SET search_path TO "+ident)
			return err
		}
	}
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, err
	}
	s := &Store{pool: pool, schema: schema}
	if err := s.migrate(ctx); err != nil {
		pool.Close()
		return nil, err
	}
	return s, nil
}

func (s *Store) Close() { s.pool.Close() }

func (s *Store) DropSchema(ctx context.Context) error {
	if s.schema == "" {
		return nil
	}
	_, err := s.pool.Exec(ctx, "DROP SCHEMA IF EXISTS "+pgx.Identifier{s.schema}.Sanitize()+" CASCADE")
	return err
}

func (s *Store) migrate(ctx context.Context) error {
	for _, q := range schemaSQL {
		if _, err := s.pool.Exec(ctx, q); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) CreateRoom(ctx context.Context, id, key string, state []byte, token, userID, name string) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx,
		`INSERT INTO rooms(id, master_key, state) VALUES ($1, $2, $3::jsonb)`,
		id, key, string(state)); err != nil {
		return mapErr(err)
	}
	if _, err := tx.Exec(ctx,
		`INSERT INTO members(token, room_id, user_id, name, master) VALUES ($1, $2, $3, $4, true)`,
		token, id, userID, name); err != nil {
		return mapErr(err)
	}
	return tx.Commit(ctx)
}

func (s *Store) LoadRoom(ctx context.Context, id string) (RoomRec, error) {
	var rec RoomRec
	err := s.pool.QueryRow(ctx, `SELECT master_key, state FROM rooms WHERE id=$1`, id).Scan(&rec.Key, &rec.State)
	if errors.Is(err, pgx.ErrNoRows) {
		return RoomRec{}, ErrNotFound
	}
	if err != nil {
		return RoomRec{}, err
	}
	rows, err := s.pool.Query(ctx, `SELECT token, user_id, name, master FROM members WHERE room_id=$1`, id)
	if err != nil {
		return RoomRec{}, err
	}
	defer rows.Close()
	for rows.Next() {
		var m MemberRow
		if err := rows.Scan(&m.Token, &m.ID, &m.Name, &m.Master); err != nil {
			return RoomRec{}, err
		}
		rec.Members = append(rec.Members, m)
	}
	return rec, rows.Err()
}

func (s *Store) SaveState(ctx context.Context, id string, state []byte) error {
	tag, err := s.pool.Exec(ctx, `UPDATE rooms SET state=$2::jsonb, updated_at=now() WHERE id=$1`, id, string(state))
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// AddMember записывает участника. Для игрока state — новый JSON стола:
// строка в members и снимок комнаты меняются в одной транзакции.
// У мастера state равен nil: в столе его нет, хватает одной вставки.
func (s *Store) AddMember(ctx context.Context, token, roomID, userID, name string, master bool, state []byte) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx,
		`INSERT INTO members(token, room_id, user_id, name, master) VALUES ($1, $2, $3, $4, $5)`,
		token, roomID, userID, name, master); err != nil {
		return mapErr(err)
	}
	if state != nil {
		tag, err := tx.Exec(ctx, `UPDATE rooms SET state=$2::jsonb, updated_at=now() WHERE id=$1`, roomID, string(state))
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return ErrNotFound
		}
	}
	return tx.Commit(ctx)
}

func (s *Store) AddMessage(ctx context.Context, roomID, author, name, text string, roll bool) (Message, error) {
	var m Message
	var ts time.Time
	err := s.pool.QueryRow(ctx,
		`INSERT INTO messages(room_id, author, name, text, roll) VALUES ($1, $2, $3, $4, $5) RETURNING id, ts`,
		roomID, author, name, text, roll).Scan(&m.ID, &ts)
	if err != nil {
		return Message{}, err
	}
	m.Author, m.Name, m.Text, m.Roll = author, name, text, roll
	m.TS = ts.UnixMilli()
	return m, nil
}

func (s *Store) DeleteMessage(ctx context.Context, roomID string, id int64, author string, master bool) (bool, error) {
	tag, err := s.pool.Exec(ctx,
		`DELETE FROM messages WHERE id=$1 AND room_id=$2 AND ($3 OR author=$4)`,
		id, roomID, master, author)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() > 0, nil
}

func (s *Store) RecentMessages(ctx context.Context, roomID string, limit int) ([]Message, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id, author, name, text, roll, ts FROM (
			SELECT id, author, name, text, roll, ts FROM messages
			WHERE room_id=$1 ORDER BY id DESC LIMIT $2
		) t ORDER BY id`, roomID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Message{}
	for rows.Next() {
		var m Message
		var ts time.Time
		if err := rows.Scan(&m.ID, &m.Author, &m.Name, &m.Text, &m.Roll, &ts); err != nil {
			return nil, err
		}
		m.TS = ts.UnixMilli()
		out = append(out, m)
	}
	return out, rows.Err()
}

func (s *Store) SaveAsset(ctx context.Context, id, roomID, mime string, data []byte) error {
	_, err := s.pool.Exec(ctx,
		`INSERT INTO assets(id, room_id, mime, data) VALUES ($1, $2, $3, $4)`,
		id, roomID, mime, data)
	return mapErr(err)
}

func (s *Store) LoadAsset(ctx context.Context, id string) (Asset, error) {
	var a Asset
	err := s.pool.QueryRow(ctx, `SELECT mime, data FROM assets WHERE id=$1`, id).Scan(&a.Mime, &a.Data)
	if errors.Is(err, pgx.ErrNoRows) {
		return Asset{}, ErrNotFound
	}
	return a, err
}

func mapErr(err error) error {
	var pg *pgconn.PgError
	if errors.As(err, &pg) && pg.Code == "23505" {
		return ErrConflict
	}
	return err
}
