package main

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/centrifugal/centrifuge"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

//go:embed migrations/*.sql
var migrations embed.FS

type server struct {
	db             *pgxpool.Pool
	node           *centrifuge.Node
	origin         string
	browserOrigins map[string]bool
	socketSources  string
	clients        map[string]bool
	secure         bool
	files          string
	web            string
	writes         sync.Mutex
	authLock       sync.Mutex
	limits         sync.Mutex
	attempts       map[string]attempt
	presenceMu     sync.Mutex
	uploadMu       sync.Mutex
	pushes         *pushService
	online         map[int64]int
}

type failure struct {
	Status  int    `json:"-"`
	Code    string `json:"code"`
	Message string `json:"message"`
}

func (f *failure) Error() string { return f.Code }

var (
	bad          = &failure{400, "invalid_request", "Проверьте данные запроса"}
	unauthorized = &failure{401, "unauthorized", "Войдите в аккаунт"}
	forbidden    = &failure{403, "forbidden", "Недостаточно прав"}
	missing      = &failure{404, "not_found", "Объект не найден"}
	conflict     = &failure{409, "conflict", "Данные уже используются"}
)

func jsonOut(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func writeError(w http.ResponseWriter, err error) {
	var f *failure
	switch {
	case errors.As(err, &f):
	case errors.Is(err, pgx.ErrNoRows):
		f = missing
	default:
		log.Printf("request failed (%T)", err)
		f = &failure{500, "internal_error", "Ошибка сервера"}
	}
	jsonOut(w, f.Status, map[string]any{"error": f})
}

func readJSON(w http.ResponseWriter, r *http.Request, value any) error {
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10))
	d.DisallowUnknownFields()
	if d.Decode(value) != nil || d.Decode(new(any)) != io.EOF {
		return bad
	}
	return nil
}

func number(s string) int64 {
	n, _ := strconv.ParseInt(s, 10, 64)
	return n
}
func pathID(r *http.Request, name string) int64 { return number(r.PathValue(name)) }
func idString(id int64) string                  { return strconv.FormatInt(id, 10) }
func since() time.Time                          { return time.Now().UTC() }

func env(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}

func migrate(ctx context.Context, db *pgxpool.Pool) error {
	tx, err := db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err = tx.Exec(ctx, "SELECT pg_advisory_xact_lock(9810121)"); err != nil {
		return err
	}
	if _, err = tx.Exec(ctx, "CREATE TABLE IF NOT EXISTS schema_migrations (name text PRIMARY KEY)"); err != nil {
		return err
	}
	entries, err := migrations.ReadDir("migrations")
	if err != nil {
		return err
	}
	for _, file := range entries {
		var applied bool
		err = tx.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM schema_migrations WHERE name=$1)", file.Name()).Scan(&applied)
		if err != nil {
			return err
		}
		if applied {
			continue
		}
		data, err := migrations.ReadFile("migrations/" + file.Name())
		if err != nil {
			return err
		}
		if _, err = tx.Exec(ctx, string(data)); err != nil {
			return err
		}
		if _, err = tx.Exec(ctx, "INSERT INTO schema_migrations VALUES ($1)", file.Name()); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

type endpoint func(http.ResponseWriter, *http.Request, session) error

type routeAdder func(string, bool, bool, endpoint)

func (s *server) routes() http.Handler {
	m := http.NewServeMux()
	add := func(pattern string, requiresAuth, serialized bool, fn endpoint) {
		m.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			var a session
			if requiresAuth {
				var err error
				a, err = s.authenticate(r)
				if err != nil {
					writeError(w, err)
					return
				}
			}
			if serialized {
				s.writes.Lock()
				defer s.writes.Unlock()
			}
			if err := fn(w, r, a); err != nil {
				writeError(w, err)
			}
		})
	}
	add("POST /api/v1/auth/register", false, false, s.register)
	add("POST /api/v1/auth/login", false, false, s.login(false))
	add("POST /api/v1/auth/device/login", false, false, s.login(true))
	add("POST /api/v1/auth/logout", true, false, s.logout)
	add("POST /api/v1/auth/ws-ticket", true, false, s.ticket)
	s.extraRoutes(add)
	add("GET /api/v1/users/me", true, false, s.me)
	add("PATCH /api/v1/users/me", true, true, s.rename)
	add("GET /api/v1/users/search", true, false, s.search)
	add("GET /api/v1/chats", true, false, s.listChats)
	add("POST /api/v1/chats", true, true, s.createChat)
	add("GET /api/v1/chats/{id}", true, false, s.getChat)
	add("DELETE /api/v1/chats/{id}", true, true, s.deleteChat)
	add("GET /api/v1/chats/{id}/members", true, false, s.members)
	add("POST /api/v1/chats/{id}/members", true, true, s.addMember)
	add("DELETE /api/v1/chats/{id}/members/{userId}", true, true, s.removeMember(false))
	add("POST /api/v1/chats/{id}/leave", true, true, s.removeMember(true))
	add("GET /api/v1/chats/{id}/messages", true, false, s.history)
	add("POST /api/v1/chats/{id}/messages", true, true, s.send)
	add("PATCH /api/v1/messages/{id}", true, true, s.changeMessage(false))
	add("DELETE /api/v1/messages/{id}", true, true, s.changeMessage(true))
	add("POST /api/v1/chats/{id}/read", true, true, s.read)
	add("POST /api/v1/files", true, false, s.upload)
	add("GET /api/v1/files/{id}", true, false, s.download)
	m.Handle("/ws", s.socket(centrifuge.NewWebsocketHandler(s.node, centrifuge.WebsocketConfig{
		CheckOrigin: func(r *http.Request) bool { return s.allowed(r.Header.Get("Origin")) },
	})))
	m.HandleFunc("/api/", func(w http.ResponseWriter, r *http.Request) { writeError(w, missing) })
	static := http.FileServer(http.Dir(s.web))
	m.Handle("/", static)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "same-origin")
		if strings.HasPrefix(r.URL.Path, "/api/") {
			w.Header().Set("Cache-Control", "no-store")
			w.Header().Add("Vary", "Origin")
			origin := r.Header.Get("Origin")
			if s.clients[origin] {
				w.Header().Set("Access-Control-Allow-Origin", origin)
				w.Header().Set("Access-Control-Allow-Headers", "Authorization, Content-Type, Range")
				w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, PATCH, DELETE, OPTIONS")
			}
			if r.Method == http.MethodOptions {
				if !s.allowed(origin) {
					writeError(w, forbidden)
					return
				}
				w.WriteHeader(http.StatusNoContent)
				return
			}
			if origin != "" && !s.allowed(origin) {
				writeError(w, forbidden)
				return
			}
			if r.Method != http.MethodGet && r.Method != http.MethodHead && r.Header.Get("Authorization") == "" &&
				r.URL.Path != "/api/v1/auth/device/login" && !(r.URL.Path == "/api/v1/auth/register" && s.clients[origin]) && !s.browserOrigin(origin) {
				writeError(w, forbidden)
				return
			}
		} else if r.URL.Path != "/ws" {
			w.Header().Set("Content-Security-Policy", "default-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' blob: data:; media-src 'self' blob:; connect-src 'self' "+s.socketSources+"; frame-ancestors 'none'; object-src 'none'; base-uri 'none'")
			if r.URL.Path == "/" {
				w.Header().Set("Cache-Control", "no-cache")
			}
		}
		m.ServeHTTP(w, r)
	})
}
func (s *server) browserOrigin(origin string) bool {
	return origin == s.origin || s.browserOrigins[origin]
}
func (s *server) allowed(origin string) bool { return s.browserOrigin(origin) || s.clients[origin] }

func waitForDatabase(ctx context.Context, db *pgxpool.Pool) error {
	ticker := time.NewTicker(400 * time.Millisecond)
	defer ticker.Stop()
	for {
		err := db.Ping(ctx)
		if err == nil {
			return nil
		}
		select {
		case <-ctx.Done():
			return err
		case <-ticker.C:
		}
	}
}

func main() {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	db, err := pgxpool.New(ctx, os.Getenv("DATABASE_URL"))
	if err != nil {
		log.Fatal("invalid DATABASE_URL")
	}
	defer db.Close()
	if err := waitForDatabase(ctx, db); err != nil {
		log.Fatal("database unavailable")
	}
	if err := migrate(ctx, db); err != nil {
		log.Fatalf("migration failed: %v", err)
	}
	node, err := centrifuge.New(centrifuge.Config{})
	if err != nil {
		log.Fatal(err)
	}
	s := &server{
		db: db, node: node, origin: env("PUBLIC_ORIGIN", "http://localhost:8080"),
		clients: make(map[string]bool), secure: os.Getenv("COOKIE_SECURE") == "true",
		files: env("FILE_DIR", "./files"), web: env("WEB_DIR", "../web/dist"), attempts: make(map[string]attempt),
	}
	s.browserOrigins = make(map[string]bool)
	s.socketSources = strings.Replace(s.origin, "http", "ws", 1)
	for _, item := range strings.Split(os.Getenv("CHAT_BROWSER_ORIGINS"), ",") {
		origin := strings.TrimSpace(item)
		if origin == "" || s.browserOrigin(origin) {
			continue
		}
		if !strings.HasPrefix(origin, "https://") || strings.ContainsAny(strings.TrimPrefix(origin, "https://"), "/?#@; \t\r\n") {
			log.Fatal("invalid CHAT_BROWSER_ORIGINS")
		}
		s.browserOrigins[origin] = true
		s.socketSources += " " + strings.Replace(origin, "https://", "wss://", 1)
	}
	if strings.HasPrefix(s.origin, "https://") {
		s.secure = true
	}
	for _, origin := range strings.Split(env("CLIENT_ORIGINS", "chat://app,https://localhost"), ",") {
		if origin = strings.TrimSpace(origin); origin != "" {
			s.clients[origin] = true
		}
	}
	if err = os.MkdirAll(filepath.Clean(s.files), 0700); err != nil {
		log.Fatal(err)
	}
	s.realtime()
	if err = node.Run(); err != nil {
		log.Fatal(err)
	}
	go s.housekeeping()
	go s.expireMessages()
	s.startPush()
	srv := &http.Server{Addr: env("LISTEN_ADDR", ":8080"), Handler: s.routes(), ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout: 90 * time.Second, WriteTimeout: 90 * time.Second, IdleTimeout: 75 * time.Second}
	log.Printf("Chat listening on %s", srv.Addr)
	if err = srv.ListenAndServe(); err != nil {
		log.Fatal(err)
	}
}
