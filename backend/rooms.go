package main

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

type folder struct {
	ID       int64  `json:"id"`
	Title    string `json:"title"`
	Position int    `json:"position"`
}

func (s *server) folders(w http.ResponseWriter, r *http.Request, a session) error {
	rows, err := s.db.Query(r.Context(), "SELECT id,title,position FROM folders WHERE user_id=$1 ORDER BY position,id", a.User)
	if err != nil {
		return err
	}
	items, err := pgx.CollectRows(rows, pgx.RowToStructByPos[folder])
	if err != nil {
		return err
	}
	jsonOut(w, 200, items)
	return nil
}
func (s *server) saveFolder(edit bool) endpoint {
	return func(w http.ResponseWriter, r *http.Request, a session) error {
		var in folder
		if err := readJSON(w, r, &in); err != nil {
			return err
		}
		in.Title = strings.TrimSpace(in.Title)
		if !validName(in.Title) || in.Position < 0 || in.Position > 10000 {
			return bad
		}
		ctx := r.Context()
		if edit {
			in.ID = pathID(r, "folderId")
			tag, err := s.db.Exec(ctx, "UPDATE folders SET title=$3,position=$4 WHERE user_id=$1 AND id=$2", a.User, in.ID, in.Title, in.Position)
			if err != nil {
				return err
			}
			if tag.RowsAffected() != 1 {
				return missing
			}
		} else if err := s.db.QueryRow(ctx, "INSERT INTO folders(user_id,title,position) VALUES ($1,$2,$3) RETURNING id", a.User, in.Title, in.Position).Scan(&in.ID); err != nil {
			return err
		}
		s.publish([]int64{a.User}, 0, "settings.updated", nil)
		jsonOut(w, 200, in)
		return nil
	}
}
func (s *server) deleteFolder(w http.ResponseWriter, r *http.Request, a session) error {
	if _, err := s.db.Exec(r.Context(), "DELETE FROM folders WHERE id=$1 AND user_id=$2", pathID(r, "folderId"), a.User); err != nil {
		return err
	}
	s.publish([]int64{a.User}, 0, "settings.updated", nil)
	w.WriteHeader(204)
	return nil
}
func (s *server) chatSettings(w http.ResponseWriter, r *http.Request, a session) error {
	var in struct {
		Pinned, Muted *bool
		FolderID      *int64 `json:"folder_id"`
	}
	if err := readJSON(w, r, &in); err != nil {
		return err
	}
	ctx := r.Context()
	id := pathID(r, "id")
	if _, _, err := membership(ctx, s.db, id, a.User); err != nil {
		return err
	}
	if in.FolderID != nil && *in.FolderID != 0 {
		var exists bool
		if err := s.db.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM folders WHERE id=$1 AND user_id=$2)", *in.FolderID, a.User).Scan(&exists); err != nil {
			return err
		}
		if !exists {
			return forbidden
		}
	}
	_, err := s.db.Exec(ctx, `INSERT INTO chat_settings(chat_id,user_id,pinned,muted,folder_id)
 VALUES ($1,$2,coalesce($3,false),coalesce($4,false),nullif($5,0))
 ON CONFLICT(chat_id,user_id) DO UPDATE SET pinned=coalesce($3,chat_settings.pinned),
 muted=coalesce($4,chat_settings.muted),folder_id=CASE WHEN $5::bigint IS NULL THEN chat_settings.folder_id ELSE nullif($5,0) END`,
		id, a.User, in.Pinned, in.Muted, in.FolderID)
	if err != nil {
		return err
	}
	s.publish([]int64{a.User}, id, "settings.updated", nil)
	w.WriteHeader(204)
	return nil
}
func (s *server) updateDetails(w http.ResponseWriter, r *http.Request, a session) error {
	var in struct {
		Title, Description *string
		Public             *bool
		AvatarID           *int64 `json:"avatar_id"`
		Timer              *int   `json:"disappearing_seconds"`
	}
	if err := readJSON(w, r, &in); err != nil {
		return err
	}
	if in.Title != nil && !validName(strings.TrimSpace(*in.Title)) || in.Description != nil && (len(*in.Description) > 4000 || strings.ContainsRune(*in.Description, 0)) ||
		in.Timer != nil && (*in.Timer < 0 || *in.Timer > 2592000) {
		return bad
	}
	id := pathID(r, "id")
	ctx := r.Context()
	kind, role, err := membership(ctx, s.db, id, a.User)
	if err != nil {
		return err
	}
	if kind == "private" && (in.Title != nil || in.Description != nil || in.Public != nil || in.AvatarID != nil) || kind != "private" && role == "member" {
		return forbidden
	}
	if in.AvatarID != nil && *in.AvatarID > 0 {
		var exists bool
		if err = s.db.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM files WHERE id=$1 AND owner_id=$2 AND mime LIKE 'image/%')", *in.AvatarID, a.User).Scan(&exists); err != nil {
			return err
		}
		if !exists {
			return forbidden
		}
	}
	_, err = s.db.Exec(ctx, `UPDATE chats SET title=coalesce($2,title),description=coalesce($3,description),public=coalesce($4,public),
  avatar_id=CASE WHEN $5::bigint IS NULL THEN avatar_id ELSE nullif($5,0) END,disappearing_seconds=coalesce($6,disappearing_seconds)
  WHERE id=$1 AND NOT EXISTS(SELECT 1 FROM chats root WHERE root.discussion_id=$1 AND coalesce($4,false))`, id, in.Title, in.Description, in.Public, in.AvatarID, in.Timer)
	if err != nil {
		return err
	}
	s.emit(id, "chat.updated", nil)
	w.WriteHeader(204)
	return nil
}
func (s *server) changeRole(w http.ResponseWriter, r *http.Request, a session) error {
	var in struct{ Role string }
	if err := readJSON(w, r, &in); err != nil {
		return err
	}
	if in.Role != "owner" && in.Role != "admin" && in.Role != "member" {
		return bad
	}
	id, target := pathID(r, "id"), pathID(r, "userId")
	if target == a.User {
		return bad
	}
	ctx := r.Context()
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	kind, role, err := membership(ctx, tx, id, a.User)
	if err != nil {
		return err
	}
	if kind == "private" || role != "owner" {
		return forbidden
	}
	tag, err := tx.Exec(ctx, "UPDATE chat_members SET role=$3 WHERE chat_id=$1 AND user_id=$2", id, target, in.Role)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return missing
	}
	if in.Role == "owner" {
		if _, err = tx.Exec(ctx, `UPDATE chat_members SET role=CASE WHEN user_id=$2 THEN 'owner' ELSE 'admin' END
   WHERE user_id IN ($2,$3) AND chat_id=(SELECT discussion_id FROM chats WHERE id=$1)`, id, target, a.User); err != nil {
			return err
		}
		if _, err = tx.Exec(ctx, "UPDATE chat_members SET role='admin' WHERE chat_id=$1 AND user_id=$2", id, a.User); err != nil {
			return err
		}
	}
	if err = tx.Commit(ctx); err != nil {
		return err
	}
	s.emit(id, "chat.updated", nil)
	w.WriteHeader(204)
	return nil
}

type publicChat struct {
	ID          int64  `json:"id"`
	Kind        string `json:"kind"`
	Title       string `json:"title"`
	Description string `json:"description"`
	AvatarID    *int64 `json:"avatar_id"`
}

func (s *server) discover(w http.ResponseWriter, r *http.Request, _ session) error {
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if len(q) > 320 {
		return bad
	}
	rows, err := s.db.Query(r.Context(), `SELECT id,kind,title,description,avatar_id FROM chats WHERE public AND kind<>'private'
 AND strpos(lower(title||' '||description),lower($1))>0 ORDER BY title,id LIMIT 30`, q)
	if err != nil {
		return err
	}
	items, err := pgx.CollectRows(rows, pgx.RowToStructByPos[publicChat])
	if err != nil {
		return err
	}
	jsonOut(w, 200, items)
	return nil
}
func joinRoom(ctx context.Context, tx pgx.Tx, id, uid int64) error {
	if err := insertMember(ctx, tx, id, uid); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `INSERT INTO chat_members(chat_id,user_id) SELECT discussion_id,$2 FROM chats WHERE id=$1 AND discussion_id IS NOT NULL
 ON CONFLICT DO NOTHING`, id, uid)
	return err
}
func (s *server) joinPublic(w http.ResponseWriter, r *http.Request, a session) error {
	ctx := r.Context()
	id := pathID(r, "id")
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var allowed bool
	if err = tx.QueryRow(ctx, `SELECT public AND kind<>'private' FROM chats WHERE id=$1`, id).Scan(&allowed); err != nil || !allowed {
		return forbidden
	}
	if err = joinRoom(ctx, tx, id, a.User); err != nil {
		return err
	}
	return s.joinResponse(w, ctx, tx, id, a.User)
}
func (s *server) joinResponse(w http.ResponseWriter, ctx context.Context, tx pgx.Tx, id, uid int64) error {
	item, err := scanChat(tx.QueryRow(ctx, chatSelect+" AND c.id=$2", uid, id))
	if err != nil {
		return err
	}
	if err = tx.Commit(ctx); err != nil {
		return err
	}
	s.emit(id, "chat.updated", nil)
	jsonOut(w, 200, item)
	return nil
}
func (s *server) invite(w http.ResponseWriter, r *http.Request, a session) error {
	id := pathID(r, "id")
	ctx := r.Context()
	kind, role, err := membership(ctx, s.db, id, a.User)
	if err != nil {
		return err
	}
	if kind == "private" || role == "member" {
		return forbidden
	}
	token := randomToken()
	until := since().Add(7 * 24 * time.Hour)
	tag, err := s.db.Exec(ctx, `INSERT INTO invitations SELECT $1,$2,$3,$4 WHERE NOT EXISTS(SELECT 1 FROM chats WHERE discussion_id=$2)`,
		tokenHash(token), id, a.User, until)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return forbidden
	}
	jsonOut(w, 201, map[string]any{"token": token, "expires_at": until})
	return nil
}
func (s *server) revokeInvites(w http.ResponseWriter, r *http.Request, a session) error {
	id := pathID(r, "id")
	ctx := r.Context()
	kind, role, err := membership(ctx, s.db, id, a.User)
	if err != nil {
		return err
	}
	if kind == "private" || role == "member" {
		return forbidden
	}
	if _, err = s.db.Exec(ctx, "DELETE FROM invitations WHERE chat_id=$1", id); err != nil {
		return err
	}
	w.WriteHeader(204)
	return nil
}
func (s *server) useInvite(join bool) endpoint {
	return func(w http.ResponseWriter, r *http.Request, a session) error {
		token := r.PathValue("token")
		if len(token) != 43 {
			return missing
		}
		ctx := r.Context()
		tx, err := s.db.Begin(ctx)
		if err != nil {
			return err
		}
		defer tx.Rollback(ctx)
		var c publicChat
		err = tx.QueryRow(ctx, `SELECT c.id,c.kind,c.title,c.description,c.avatar_id FROM invitations i JOIN chats c ON c.id=i.chat_id
  WHERE i.token_hash=$1 AND i.expires_at>now()`, tokenHash(token)).Scan(&c.ID, &c.Kind, &c.Title, &c.Description, &c.AvatarID)
		if err != nil {
			return err
		}
		if !join {
			jsonOut(w, 200, c)
			return nil
		}
		if err = joinRoom(ctx, tx, c.ID, a.User); err != nil {
			return err
		}
		return s.joinResponse(w, ctx, tx, c.ID, a.User)
	}
}
