package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"net"
	"net/http"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"golang.org/x/crypto/argon2"
)

const cookieName = "chat_session"
const sessionTime = 30 * 24 * time.Hour

type user struct {
	ID    int64  `json:"id"`
	Login string `json:"login"`
	Name  string `json:"name"`
}
type session struct {
	ID, User int64
	Device   bool
	Expires  time.Time
}
type attempt struct {
	count int
	until time.Time
}

var validLogin = regexp.MustCompile(`^[A-Za-z0-9_]{3,32}$`)

func randomToken() string { return base64.RawURLEncoding.EncodeToString(randBytes(32)) }
func randBytes(n int) []byte {
	bytes := make([]byte, n)
	if _, err := rand.Read(bytes); err != nil {
		panic(err)
	}
	return bytes
}
func tokenHash(token string) []byte {
	h := sha256.Sum256([]byte(token))
	return h[:]
}
func passwordHash(password string, salt []byte) []byte {
	return argon2.IDKey([]byte(password), salt, 3, 64*1024, 2, 32)
}
func unique(err error) bool {
	var pg *pgconn.PgError
	return errors.As(err, &pg) && pg.Code == "23505"
}
func (s *server) allowAttempt(r *http.Request, login string) bool {
	ip, _, _ := net.SplitHostPort(r.RemoteAddr)
	keys := []string{"ip:" + ip}
	if validLogin.MatchString(login) {
		keys = append(keys, "login:"+strings.ToLower(login))
	}
	s.limits.Lock()
	defer s.limits.Unlock()
	now := since()
	// Also cap the number of unexpired buckets.
	if len(s.attempts) > 50000 {
		return false
	}
	limits := []int{120, 12}
	for i, k := range keys {
		a := s.attempts[k]
		if now.After(a.until) {
			a = attempt{until: now.Add(10 * time.Minute)}
		}
		if a.count >= limits[i] {
			return false
		}
		a.count++
		s.attempts[k] = a
	}
	return true
}
func credentials(w http.ResponseWriter, r *http.Request) (string, string, string, error) {
	var input struct{ Login, Password, Name string }
	err := readJSON(w, r, &input)
	return strings.TrimSpace(input.Login), input.Password, strings.TrimSpace(input.Name), err
}
func validName(name string) bool {
	return name != "" && utf8.RuneCountInString(name) <= 80 && !strings.ContainsRune(name, 0)
}
func (s *server) register(w http.ResponseWriter, r *http.Request, _ session) error {
	login, password, name, err := credentials(w, r)
	if err != nil {
		return err
	}
	if !s.allowAttempt(r, login) {
		return &failure{429, "rate_limited", "Слишком много попыток. Попробуйте позже."}
	}
	if name == "" {
		name = login
	}
	if !validLogin.MatchString(login) || len(password) < 8 || len(password) > 256 || !validName(name) {
		return bad
	}
	salt := randBytes(16)
	hash := append(salt, passwordHash(password, salt)...)
	u := user{Login: login, Name: name}
	err = s.db.QueryRow(r.Context(), "INSERT INTO users(login,name,password_hash) VALUES ($1,$2,$3) RETURNING id", login, name, hash).Scan(&u.ID)
	if unique(err) {
		return &failure{409, "login_taken", "Этот логин уже занят"}
	}
	if err != nil {
		return err
	}
	if s.clients[r.Header.Get("Origin")] {
		jsonOut(w, 201, map[string]any{"user": u})
		return nil
	}
	return s.startSession(w, r, u, false, 201)
}
func (s *server) login(device bool) endpoint {
	return func(w http.ResponseWriter, r *http.Request, _ session) error {
		login, password, _, err := credentials(w, r)
		if err != nil {
			return err
		}
		if !s.allowAttempt(r, login) {
			return &failure{429, "rate_limited", "Слишком много попыток. Попробуйте позже."}
		}
		invalid := &failure{401, "invalid_credentials", "Неверный логин или пароль"}
		if (!validLogin.MatchString(login) && !validEmail(login)) || len(password) > 256 {
			return invalid
		}
		var u user
		var hashed []byte
		err = s.db.QueryRow(r.Context(), "SELECT id, login, name, password_hash FROM users WHERE normalized_login=lower($1) OR lower(email)=lower($1)", login).Scan(&u.ID, &u.Login, &u.Name, &hashed)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if len(hashed) != 48 {
			hashed = make([]byte, 48)
		}
		if subtle.ConstantTimeCompare(passwordHash(password, hashed[:16]), hashed[16:]) != 1 || u.ID == 0 {
			return invalid
		}
		return s.startSession(w, r, u, device, 200)
	}
}
func (s *server) startSession(w http.ResponseWriter, r *http.Request, u user, device bool, status int) error {
	token := randomToken()
	until := since().Add(sessionTime)
	_, err := s.db.Exec(r.Context(), "INSERT INTO sessions(token_hash,user_id,device,expires_at,created_at,client_name) VALUES ($1,$2,$3,$4,now(),left($5,160))", tokenHash(token), u.ID, device, until, r.UserAgent())
	if err != nil {
		return err
	}
	response := map[string]any{"user": u}
	if device {
		response["token"] = token
	} else {
		s.cookie(w, token, int(sessionTime.Seconds()))
	}
	jsonOut(w, status, response)
	return nil
}
func (s *server) cookie(w http.ResponseWriter, token string, max int) {
	http.SetCookie(w, &http.Cookie{Name: cookieName, Value: token, Path: "/", HttpOnly: true, SameSite: http.SameSiteLaxMode, Secure: s.secure, MaxAge: max})
}
func (s *server) resolve(ctx context.Context, token string, device bool) (session, error) {
	var a session
	if len(token) != 43 {
		return a, unauthorized
	}
	err := s.db.QueryRow(ctx, "SELECT id,user_id,device,expires_at FROM sessions WHERE token_hash=$1 AND device=$2 AND expires_at>now()", tokenHash(token), device).Scan(&a.ID, &a.User, &a.Device, &a.Expires)
	if errors.Is(err, pgx.ErrNoRows) {
		err = unauthorized
	}
	return a, err
}
func (s *server) authenticate(r *http.Request) (session, error) {
	if value := r.Header.Get("Authorization"); value != "" {
		token, ok := strings.CutPrefix(value, "Bearer ")
		if !ok {
			return session{}, unauthorized
		}
		return s.resolve(r.Context(), token, true)
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead && !s.browserOrigin(r.Header.Get("Origin")) {
		return session{}, forbidden
	}
	c, err := r.Cookie(cookieName)
	if err != nil {
		return session{}, unauthorized
	}
	return s.resolve(r.Context(), c.Value, false)
}
func (s *server) logout(w http.ResponseWriter, r *http.Request, a session) error {
	s.authLock.Lock()
	_, err := s.db.Exec(r.Context(), "DELETE FROM sessions WHERE id=$1", a.ID)
	if err == nil {
		_ = s.node.Disconnect(idString(a.ID))
	}
	s.authLock.Unlock()
	if err != nil {
		return err
	}
	if !a.Device {
		s.cookie(w, "", -1)
	}
	w.WriteHeader(204)
	return nil
}
func (s *server) me(w http.ResponseWriter, r *http.Request, a session) error {
	u := user{ID: a.User}
	err := s.db.QueryRow(r.Context(), "SELECT login,name FROM users WHERE id=$1", a.User).Scan(&u.Login, &u.Name)
	if err == nil {
		jsonOut(w, 200, u)
	}
	return err
}
func (s *server) rename(w http.ResponseWriter, r *http.Request, a session) error {
	var input struct{ Name string }
	if err := readJSON(w, r, &input); err != nil {
		return err
	}
	input.Name = strings.TrimSpace(input.Name)
	if !validName(input.Name) {
		return bad
	}
	u := user{ID: a.User, Name: input.Name}
	err := s.db.QueryRow(r.Context(), "UPDATE users SET name=$2 WHERE id=$1 RETURNING login", a.User, u.Name).Scan(&u.Login)
	if err != nil {
		return err
	}
	rows, err := s.db.Query(r.Context(), "SELECT chat_id FROM chat_members WHERE user_id=$1", a.User)
	if err == nil {
		ids, _ := pgx.CollectRows(rows, pgx.RowTo[int64])
		for _, id := range ids {
			s.emit(id, "chat.updated", nil)
		}
	}
	jsonOut(w, 200, u)
	return nil
}
func (s *server) search(w http.ResponseWriter, r *http.Request, a session) error {
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	result := []user{}
	if q != "" && validName(q) {
		rows, err := s.db.Query(r.Context(), "SELECT u.id,u.login,coalesce(nullif(k.alias,''),u.name) FROM users u LEFT JOIN contacts k ON k.owner_id=$1 AND k.user_id=u.id WHERE u.id<>$1 AND (u.normalized_login=lower($2) OR lower(u.name)=lower($2) OR (k.user_id IS NOT NULL AND strpos(lower(k.alias||' '||u.name||' '||u.login),lower($2))>0) OR (EXISTS(SELECT 1 FROM private_chats p WHERE (p.first_user=$1 AND p.second_user=u.id) OR (p.second_user=$1 AND p.first_user=u.id)) AND strpos(lower(u.name||' '||u.login),lower($2))>0)) ORDER BY u.normalized_login LIMIT 20", a.User, q)
		if err != nil {
			return err
		}
		result, err = pgx.CollectRows(rows, pgx.RowToStructByPos[user])
		if err != nil {
			return err
		}
	}
	jsonOut(w, 200, result)
	return nil
}
