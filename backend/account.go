package main

import (
	"context"
	"crypto/subtle"
	"net/http"
	"net/mail"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

func validEmail(s string) bool {
	if len(s) > 254 {
		return false
	}
	address, err := mail.ParseAddress(s)
	return err == nil && address.Address == s && strings.Contains(s, "@")
}

func (s *server) profile(w http.ResponseWriter, r *http.Request, a session) error {
	id := pathID(r, "userId")
	var email *string
	var avatar *int64
	var seen *time.Time
	var u user
	err := s.db.QueryRow(r.Context(), `SELECT u.id,u.login,coalesce(nullif(c.alias,''),u.name),
 CASE WHEN u.id=$1 THEN u.email END,u.avatar_id,u.last_seen_at
 FROM users u LEFT JOIN contacts c ON c.owner_id=$1 AND c.user_id=u.id WHERE u.id=$2`, a.User, id).Scan(&u.ID, &u.Login, &u.Name, &email, &avatar, &seen)
	if err != nil {
		return err
	}
	jsonOut(w, 200, map[string]any{"id": u.ID, "login": u.Login, "name": u.Name, "email": email, "avatar_id": avatar, "last_seen_at": seen, "online": s.present(id)})
	return nil
}

func (s *server) accountSettings(w http.ResponseWriter, r *http.Request, a session) error {
	var in struct {
		Email    *string
		AvatarID *int64 `json:"avatar_id"`
	}
	if err := readJSON(w, r, &in); err != nil {
		return err
	}
	ctx := r.Context()
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if in.Email != nil {
		email := strings.TrimSpace(*in.Email)
		if email != "" && !validEmail(email) {
			return bad
		}
		if _, err = tx.Exec(ctx, "UPDATE users SET email=nullif(lower($2),'') WHERE id=$1", a.User, email); unique(err) {
			return conflict
		} else if err != nil {
			return err
		}
	}
	if in.AvatarID != nil {
		var exists bool
		if *in.AvatarID != 0 {
			if err = tx.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM files WHERE id=$1 AND owner_id=$2 AND mime LIKE 'image/%')", *in.AvatarID, a.User).Scan(&exists); err != nil {
				return err
			}
			if !exists {
				return forbidden
			}
		}
		if _, err = tx.Exec(ctx, "UPDATE users SET avatar_id=nullif($2,0) WHERE id=$1", a.User, *in.AvatarID); err != nil {
			return err
		}
	}
	if err = tx.Commit(ctx); err != nil {
		return err
	}
	s.publish([]int64{a.User}, 0, "account.updated", nil)
	w.WriteHeader(204)
	return nil
}

func (s *server) changePassword(w http.ResponseWriter, r *http.Request, a session) error {
	var in struct{ Current, Password string }
	if err := readJSON(w, r, &in); err != nil {
		return err
	}
	if len(in.Password) < 8 || len(in.Password) > 256 || len(in.Current) > 256 {
		return bad
	}
	if !s.allowAttempt(r, "") {
		return &failure{429, "rate_limited", "Слишком много попыток"}
	}
	ctx := r.Context()
	var previous []byte
	if err := s.db.QueryRow(ctx, "SELECT password_hash FROM users WHERE id=$1", a.User).Scan(&previous); err != nil {
		return err
	}
	if len(previous) != 48 || subtle.ConstantTimeCompare(passwordHash(in.Current, previous[:16]), previous[16:]) != 1 {
		return &failure{400, "incorrect_password", "Текущий пароль неверен"}
	}
	salt := randBytes(16)
	tag, err := s.db.Exec(ctx, "UPDATE users SET password_hash=$2 WHERE id=$1 AND password_hash=$3", a.User, append(salt, passwordHash(in.Password, salt)...), previous)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return conflict
	}
	w.WriteHeader(204)
	return nil
}

func (s *server) devices(w http.ResponseWriter, r *http.Request, a session) error {
	type device struct {
		ID      int64      `json:"id"`
		Label   string     `json:"label"`
		Created *time.Time `json:"created_at"`
		Expires time.Time  `json:"expires_at"`
		Current bool       `json:"current"`
	}
	rows, err := s.db.Query(r.Context(), `SELECT id,coalesce(nullif(client_name,''),CASE WHEN device THEN 'Приложение' ELSE 'Браузер' END),created_at,expires_at,id=$1
 FROM sessions WHERE user_id=$2 AND expires_at>now() ORDER BY id DESC`, a.ID, a.User)
	if err != nil {
		return err
	}
	items, err := pgx.CollectRows(rows, pgx.RowToStructByPos[device])
	if err != nil {
		return err
	}
	jsonOut(w, 200, items)
	return nil
}
func (s *server) revokeDevices(all bool) endpoint {
	return func(w http.ResponseWriter, r *http.Request, a session) error {
		id := pathID(r, "sessionId")
		if !all && id == a.ID {
			return s.logout(w, r, a)
		}
		s.authLock.Lock()
		defer s.authLock.Unlock()
		rows, err := s.db.Query(r.Context(), "DELETE FROM sessions WHERE user_id=$1 AND id<>$2 AND ($3 OR id=$4) RETURNING id", a.User, a.ID, all, id)
		if err != nil {
			return err
		}
		ids, err := pgx.CollectRows(rows, pgx.RowTo[int64])
		if err != nil {
			return err
		}
		for _, id := range ids {
			_ = s.node.Disconnect(idString(id))
		}
		w.WriteHeader(204)
		return nil
	}
}

func (s *server) contacts(w http.ResponseWriter, r *http.Request, a session) error {
	type entry struct {
		ID      int64  `json:"id"`
		Login   string `json:"login"`
		Name    string `json:"name"`
		Alias   string `json:"alias"`
		Blocked bool   `json:"blocked"`
		Saved   bool   `json:"saved"`
	}
	rows, err := s.db.Query(r.Context(), `SELECT u.id,u.login,u.name,coalesce(c.alias,''),b.user_id IS NOT NULL,c.user_id IS NOT NULL
 FROM users u LEFT JOIN contacts c ON c.user_id=u.id AND c.owner_id=$1 LEFT JOIN blocks b ON b.user_id=u.id AND b.owner_id=$1
 WHERE c.user_id IS NOT NULL OR b.user_id IS NOT NULL ORDER BY lower(coalesce(nullif(c.alias,''),u.name)),u.id`, a.User)
	if err != nil {
		return err
	}
	items, err := pgx.CollectRows(rows, pgx.RowToStructByPos[entry])
	if err != nil {
		return err
	}
	jsonOut(w, 200, items)
	return nil
}
func (s *server) contact(setting string) endpoint {
	return func(w http.ResponseWriter, r *http.Request, a session) error {
		id := pathID(r, "userId")
		if id == a.User || id < 1 {
			return bad
		}
		ctx := r.Context()
		if r.Method == http.MethodDelete {
			if _, err := s.db.Exec(ctx, "DELETE FROM "+setting+" WHERE owner_id=$1 AND user_id=$2", a.User, id); err != nil {
				return err
			}
		} else {
			var exists bool
			if err := s.db.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM users WHERE id=$1)", id).Scan(&exists); err != nil {
				return err
			}
			if !exists {
				return missing
			}
			if setting == "contacts" {
				var in struct{ Alias string }
				if err := readJSON(w, r, &in); err != nil {
					return err
				}
				in.Alias = strings.TrimSpace(in.Alias)
				if in.Alias != "" && !validName(in.Alias) {
					return bad
				}
				if _, err := s.db.Exec(ctx, `INSERT INTO contacts VALUES ($1,$2,$3) ON CONFLICT(owner_id,user_id) DO UPDATE SET alias=excluded.alias`, a.User, id, in.Alias); err != nil {
					return err
				}
			} else if _, err := s.db.Exec(ctx, "INSERT INTO blocks VALUES ($1,$2) ON CONFLICT DO NOTHING", a.User, id); err != nil {
				return err
			}
		}
		s.publish([]int64{a.User}, 0, "account.updated", nil)
		w.WriteHeader(204)
		return nil
	}
}
func blocked(ctx context.Context, q queries, chatID int64) (bool, error) {
	var value bool
	err := q.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM private_chats p JOIN blocks b
 ON (b.owner_id=p.first_user AND b.user_id=p.second_user) OR (b.owner_id=p.second_user AND b.user_id=p.first_user)
 WHERE p.chat_id=$1)`, chatID).Scan(&value)
	return value, err
}

func (s *server) present(id int64) bool {
	s.presenceMu.Lock()
	defer s.presenceMu.Unlock()
	return s.online[id] > 0
}
