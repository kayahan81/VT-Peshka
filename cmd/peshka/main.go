package main

import (
	"context"
	"flag"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"peshka/internal/api"
	"peshka/internal/engine"
	"peshka/internal/store"
)

// Сервер виртуального стола для фронтенда в каталоге web.
//
//	set DATABASE_URL=postgres://peshka:peshka@127.0.0.1:5432/peshka?sslmode=disable
//	go run ./cmd/peshka -addr :5500 -web web
func main() {
	addr := flag.String("addr", listenAddr(os.Getenv("PORT")), "адрес HTTP")
	web := flag.String("web", "web", "каталог фронтенда: html, css, js, assets")
	flag.Parse()

	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		log.Fatal("задайте DATABASE_URL, например postgres://peshka:peshka@127.0.0.1:5432/peshka?sslmode=disable")
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	db, err := store.Open(ctx, dsn)
	if err != nil {
		log.Fatal(err)
	}
	defer db.Close()

	hub := engine.NewHub(db)
	defer hub.Close()

	srv := &http.Server{
		Addr:              *addr,
		Handler:           api.New(hub, db, *web).Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}
	go func() {
		log.Printf("Пешка слушает %s", *addr)
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatal(err)
		}
	}()

	<-ctx.Done()
	shut, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := srv.Shutdown(shut); err != nil {
		log.Println("остановка:", err)
	}
}

func listenAddr(v string) string {
	v = strings.TrimSpace(v)
	if v == "" {
		return ":5500"
	}
	if !strings.Contains(v, ":") {
		return ":" + v
	}
	return v
}
