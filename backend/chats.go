package main

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

type queries interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
	QueryRow(context.Context, string, ...any) pgx.Row
}

type chat struct {
	ID                int64      `json:"id"`
	Kind              string     `json:"kind"`
	Title             string     `json:"title"`
	PeerID            *int64     `json:"peer_id"`
	Role              string     `json:"role"`
	LastRead          int64      `json:"last_read_seq"`
	PeerRead          int64      `json:"peer_read_seq"`
	Unread            int64      `json:"unread"`
	Preview           string     `json:"preview"`
	LatestAt          *time.Time `json:"latest_at"`
	LatestSeq         int64      `json:"latest_seq"`
	Pinned            bool       `json:"pinned"`
	Muted             bool       `json:"muted"`
	FolderID          *int64     `json:"folder_id"`
	Description       string     `json:"description"`
	Public            bool       `json:"public"`
	AvatarID          *int64     `json:"avatar_id"`
	Timer             int        `json:"disappearing_seconds"`
	DiscussionID      *int64     `json:"discussion_id"`
	PeerDelivered     int64      `json:"peer_delivered_seq"`
	HistoryClearedSeq int64      `json:"history_cleared_seq"`
}

const chatSelect = `
SELECT c.id,c.kind,CASE WHEN c.kind<>'private' THEN c.title ELSE COALESCE(NULLIF(k.alias,''),p.name,'') END,
       p.id,mine.role,COALESCE(mine.last_read_seq,0),COALESCE(other.last_read_seq,0),
       (SELECT count(*) FROM messages m WHERE m.chat_id=c.id AND m.deleted_at IS NULL AND (m.expires_at IS NULL OR m.expires_at>now())
           AND m.sender_id<>$1 AND m.seq>COALESCE(mine.last_read_seq,0)),
       COALESCE(NULLIF(latest.body,''),f.name,''),latest.created_at,c.next_seq-1,
 COALESCE(settings.pinned,false),COALESCE(settings.muted,false),settings.folder_id,c.description,c.public,COALESCE(c.avatar_id,p.avatar_id),c.disappearing_seconds,c.discussion_id,COALESCE(other.delivered_seq,0),c.history_cleared_seq
FROM chat_members mine
JOIN chats c ON c.id=mine.chat_id
LEFT JOIN chat_members other ON c.kind='private' AND other.chat_id=c.id AND other.user_id<>$1
LEFT JOIN users p ON p.id=other.user_id
LEFT JOIN contacts k ON k.owner_id=$1 AND k.user_id=p.id
LEFT JOIN chat_settings settings ON settings.user_id=$1 AND settings.chat_id=c.id
LEFT JOIN LATERAL (
    SELECT body,created_at,file_id FROM messages WHERE chat_id=c.id AND deleted_at IS NULL AND (expires_at IS NULL OR expires_at>now())
    ORDER BY seq DESC LIMIT 1
) latest ON true
LEFT JOIN files f ON f.id=latest.file_id
WHERE mine.user_id=$1`

func scanChat(row pgx.Row) (chat, error) {
	var c chat
	err := row.Scan(&c.ID, &c.Kind, &c.Title, &c.PeerID, &c.Role, &c.LastRead, &c.PeerRead, &c.Unread, &c.Preview, &c.LatestAt, &c.LatestSeq, &c.Pinned, &c.Muted, &c.FolderID, &c.Description, &c.Public, &c.AvatarID, &c.Timer, &c.DiscussionID, &c.PeerDelivered, &c.HistoryClearedSeq)
	return c, err
}
func (s *server) listChats(w http.ResponseWriter, r *http.Request, a session) error {
	rows, err := s.db.Query(r.Context(), chatSelect+" AND NOT EXISTS(SELECT 1 FROM chats root WHERE root.discussion_id=c.id) ORDER BY COALESCE(settings.pinned,false) DESC,latest.created_at DESC NULLS LAST,c.id DESC", a.User)
	if err != nil {
		return err
	}
	items, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (chat, error) { return scanChat(row) })
	if err != nil {
		return err
	}
	jsonOut(w, 200, items)
	return nil
}
func (s *server) getChat(w http.ResponseWriter, r *http.Request, a session) error {
	c, err := scanChat(s.db.QueryRow(r.Context(), chatSelect+" AND c.id=$2", a.User, pathID(r, "id")))
	if errors.Is(err, pgx.ErrNoRows) {
		return forbidden
	}
	if err == nil {
		jsonOut(w, 200, c)
	}
	return err
}

func membership(ctx context.Context, q queries, chatID, userID int64) (string, string, error) {
	var kind, role string
	err := q.QueryRow(ctx, `
		SELECT c.kind,m.role FROM chats c JOIN chat_members m ON c.id=m.chat_id
		WHERE c.id=$1 AND m.user_id=$2 AND NOT EXISTS(SELECT 1 FROM chats root WHERE root.discussion_id=c.id AND NOT EXISTS(SELECT 1 FROM chat_members source WHERE source.chat_id=root.id AND source.user_id=$2))`, chatID, userID).Scan(&kind, &role)
	if errors.Is(err, pgx.ErrNoRows) {
		err = forbidden
	}
	return kind, role, err
}

func (s *server) createChat(w http.ResponseWriter, r *http.Request, a session) error {
	var input struct {
		Kind        string  `json:"kind"`
		Title       string  `json:"title"`
		UserID      int64   `json:"user_id"`
		MemberIDs   []int64 `json:"member_ids"`
		Description string
		Public      bool
	}
	if err := readJSON(w, r, &input); err != nil {
		return err
	}
	input.Title = strings.TrimSpace(input.Title)
	if input.Kind != "private" && input.Kind != "group" && input.Kind != "channel" {
		return bad
	}
	if input.Kind == "private" && (input.UserID <= 0 || input.UserID == a.User) {
		return bad
	}
	if input.Kind != "private" && (!validName(input.Title) || len(input.MemberIDs) > 100 || len(input.Description) > 4000 || strings.ContainsRune(input.Description, 0)) {
		return bad
	}
	ctx := r.Context()
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var id int64
	if input.Kind == "private" {
		first, second := min(a.User, input.UserID), max(a.User, input.UserID)
		if _, err = tx.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtextextended($1, 551))", idString(first)+":"+idString(second)); err != nil {
			return err
		}
		err = tx.QueryRow(ctx, "SELECT chat_id FROM private_chats WHERE first_user=$1 AND second_user=$2", first, second).Scan(&id)
		if err == nil {
			c, err := scanChat(tx.QueryRow(ctx, chatSelect+" AND c.id=$2", a.User, id))
			if err == nil {
				jsonOut(w, 200, c)
			}
			return err
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if err = tx.QueryRow(ctx, "INSERT INTO chats(kind) VALUES ('private') RETURNING id").Scan(&id); err != nil {
			return err
		}
		tag, err := tx.Exec(ctx, "INSERT INTO private_chats SELECT $1,$2,$3 WHERE EXISTS(SELECT 1 FROM users WHERE id=$4)", id, first, second, input.UserID)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return missing
		}
		_, err = tx.Exec(ctx, "INSERT INTO chat_members(chat_id,user_id) VALUES ($1,$2),($1,$3)", id, first, second)
		if err != nil {
			return err
		}
	} else {
		var discussion *int64
		if input.Kind == "channel" {
			var groupID int64
			if err = tx.QueryRow(ctx, "INSERT INTO chats(kind,title) VALUES ('group',$1) RETURNING id", input.Title).Scan(&groupID); err != nil {
				return err
			}
			if _, err = tx.Exec(ctx, "INSERT INTO chat_members(chat_id,user_id,role) VALUES ($1,$2,'owner')", groupID, a.User); err != nil {
				return err
			}
			discussion = &groupID
		}
		if err = tx.QueryRow(ctx, "INSERT INTO chats(kind,title,description,public,discussion_id) VALUES ($1,$2,$3,$4,$5) RETURNING id", input.Kind, input.Title, input.Description, input.Public, discussion).Scan(&id); err != nil {
			return err
		}
		if _, err = tx.Exec(ctx, "INSERT INTO chat_members(chat_id,user_id,role) VALUES ($1,$2,'owner')", id, a.User); err != nil {
			return err
		}
		for _, userID := range input.MemberIDs {
			if userID == a.User {
				continue
			}
			if err := joinRoom(ctx, tx, id, userID); err != nil {
				return err
			}
		}
	}
	c, err := scanChat(tx.QueryRow(ctx, chatSelect+" AND c.id=$2", a.User, id))
	if err != nil {
		return err
	}
	if err = tx.Commit(ctx); err != nil {
		return err
	}
	s.emit(id, "chat.updated", nil)
	jsonOut(w, 201, c)
	return nil
}

func insertMember(ctx context.Context, tx pgx.Tx, id, userID int64) error {
	var uid int64
	if err := tx.QueryRow(ctx, "SELECT id FROM users WHERE id=$1", userID).Scan(&uid); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, "INSERT INTO chat_members(chat_id,user_id) VALUES ($1,$2) ON CONFLICT DO NOTHING", id, uid)
	return err
}

func (s *server) members(w http.ResponseWriter, r *http.Request, a session) error {
	ctx, id := r.Context(), pathID(r, "id")
	tx, err := s.db.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, _, err = membership(ctx, tx, id, a.User); err != nil {
		return err
	}
	type member struct {
		ID    int64  `json:"id"`
		Login string `json:"login"`
		Name  string `json:"name"`
		Role  string `json:"role"`
	}
	rows, err := tx.Query(ctx, `SELECT u.id,u.login,u.name,m.role FROM chat_members m JOIN users u ON u.id=m.user_id
		WHERE m.chat_id=$1 ORDER BY m.role DESC,u.normalized_login`, id)
	if err != nil {
		return err
	}
	items, err := pgx.CollectRows(rows, pgx.RowToStructByPos[member])
	if err == nil {
		jsonOut(w, 200, items)
	}
	return err
}
func (s *server) addMember(w http.ResponseWriter, r *http.Request, a session) error {
	var input struct {
		UserID int64 `json:"user_id"`
	}
	if err := readJSON(w, r, &input); err != nil {
		return err
	}
	ctx, id := r.Context(), pathID(r, "id")
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	kind, role, err := membership(ctx, tx, id, a.User)
	if err != nil {
		return err
	}
	if kind == "private" || role == "member" {
		return forbidden
	}
	var internal bool
	if err = tx.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM chats WHERE discussion_id=$1)", id).Scan(&internal); err != nil {
		return err
	}
	if internal {
		return forbidden
	}
	if err = joinRoom(ctx, tx, id, input.UserID); err != nil {
		return err
	}
	if err = tx.Commit(ctx); err != nil {
		return err
	}
	s.emit(id, "chat.updated", nil)
	w.WriteHeader(204)
	return nil
}
func (s *server) removeMember(leave bool) endpoint {
	return func(w http.ResponseWriter, r *http.Request, a session) error {
		ctx, id := r.Context(), pathID(r, "id")
		who := pathID(r, "userId")
		if leave {
			who = a.User
		}
		kind, role, err := membership(ctx, s.db, id, a.User)
		if err != nil {
			return err
		}
		if kind == "private" || (leave && role == "owner") || (!leave && role == "member") {
			return forbidden
		}
		tx, err := s.db.Begin(ctx)
		if err != nil {
			return err
		}
		defer tx.Rollback(ctx)
		tag, err := tx.Exec(ctx, "DELETE FROM chat_members WHERE chat_id=$1 AND user_id=$2 AND role<>'owner' AND ($3 OR role='member')", id, who, leave || role == "owner")
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return missing
		}
		var discussion *int64
		if err = tx.QueryRow(ctx, "SELECT discussion_id FROM chats WHERE id=$1", id).Scan(&discussion); err != nil {
			return err
		}
		if discussion != nil {
			if _, err = tx.Exec(ctx, "DELETE FROM chat_members WHERE chat_id=$1 AND user_id=$2", *discussion, who); err != nil {
				return err
			}
		}
		if err = tx.Commit(ctx); err != nil {
			return err
		}
		s.publish([]int64{who}, id, "chat.removed", nil)
		if discussion != nil {
			s.publish([]int64{who}, *discussion, "chat.removed", nil)
		}
		s.emit(id, "chat.updated", nil)
		w.WriteHeader(204)
		return nil
	}
}
func (s *server) deleteChat(w http.ResponseWriter, r *http.Request, a session) error {
	ctx, id := r.Context(), pathID(r, "id")
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	kind, role, err := membership(ctx, tx, id, a.User)
	if err != nil {
		return err
	}
	if kind == "private" || role == "member" {
		return forbidden
	}
	if role != "owner" {
		return forbidden
	}
	var discussion *int64
	if err = tx.QueryRow(ctx, "SELECT discussion_id FROM chats WHERE id=$1", id).Scan(&discussion); err != nil {
		return err
	}
	ids, err := s.participants(ctx, tx, id)
	if err != nil {
		return err
	}
	if _, err = tx.Exec(ctx, "DELETE FROM chats WHERE id=$1 OR id=$2", id, discussion); err != nil {
		return err
	}
	if err = tx.Commit(ctx); err != nil {
		return err
	}
	s.publish(ids, id, "chat.removed", nil)
	if discussion != nil {
		s.publish(ids, *discussion, "chat.removed", nil)
	}
	w.WriteHeader(204)
	return nil
}
