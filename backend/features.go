package main

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

func (s *server) extraRoutes(add routeAdder) {
	add("GET /api/v1/users/{userId}/profile", true, false, s.profile)
	add("PATCH /api/v1/users/me/settings", true, true, s.accountSettings)
	add("POST /api/v1/users/me/password", true, false, s.changePassword)
	add("GET /api/v1/sessions", true, false, s.devices)
	add("GET /api/v1/push/config", true, false, s.pushConfig)
	add("PUT /api/v1/push/subscription", true, false, s.savePush)
	add("DELETE /api/v1/push/subscription", true, false, s.deletePush)
	add("DELETE /api/v1/sessions/{sessionId}", true, false, s.revokeDevices(false))
	add("DELETE /api/v1/sessions", true, false, s.revokeDevices(true))
	add("GET /api/v1/contacts", true, false, s.contacts)
	for _, table := range []string{"contacts", "blocks"} {
		add("PUT /api/v1/"+table+"/{userId}", true, true, s.contact(table))
		add("DELETE /api/v1/"+table+"/{userId}", true, true, s.contact(table))
	}
	add("GET /api/v1/folders", true, false, s.folders)
	add("POST /api/v1/folders", true, true, s.saveFolder(false))
	add("PATCH /api/v1/folders/{folderId}", true, true, s.saveFolder(true))
	add("DELETE /api/v1/folders/{folderId}", true, true, s.deleteFolder)
	add("PATCH /api/v1/chats/{id}/settings", true, true, s.chatSettings)
	add("PATCH /api/v1/chats/{id}/details", true, true, s.updateDetails)
	add("PATCH /api/v1/chats/{id}/members/{userId}", true, true, s.changeRole)
	add("GET /api/v1/chats/discover", true, false, s.discover)
	add("POST /api/v1/chats/{id}/join", true, true, s.joinPublic)
	add("POST /api/v1/chats/{id}/invitations", true, true, s.invite)
	add("DELETE /api/v1/chats/{id}/invitations", true, true, s.revokeInvites)
	add("GET /api/v1/invitations/{token}", true, false, s.useInvite(false))
	add("POST /api/v1/invitations/{token}", true, true, s.useInvite(true))
	add("GET /api/v1/messages/search", true, false, s.searchMessages)
	add("GET /api/v1/chats/{id}/around/{messageId}", true, false, s.aroundMessage)
	add("GET /api/v1/chats/{id}/gallery", true, false, s.gallery)
	add("GET /api/v1/chats/{id}/pins", true, false, s.pins)
	add("PUT /api/v1/messages/{id}/pin", true, true, s.pin(false))
	add("DELETE /api/v1/messages/{id}/pin", true, true, s.pin(true))
	add("GET /api/v1/chats/{id}/reactions", true, false, s.reactions)
	add("PUT /api/v1/messages/{id}/reactions", true, true, s.react(false))
	add("DELETE /api/v1/messages/{id}/reactions", true, true, s.react(true))
	add("POST /api/v1/chats/{id}/typing", true, false, s.typing)
	add("POST /api/v1/chats/{id}/delivered", true, true, s.delivered)
	add("GET /api/v1/messages/{id}/receipts", true, false, s.receipts)
	add("DELETE /api/v1/chats/{id}/history", true, true, s.clearHistory)
	add("POST /api/v1/uploads", true, true, s.beginUpload)
	add("GET /api/v1/uploads/{uploadId}", true, false, s.uploadStatus)
	add("PUT /api/v1/uploads/{uploadId}", true, false, s.appendUpload)
}

type compactMessage struct {
	ID       int64  `json:"id"`
	ChatID   int64  `json:"chat_id"`
	Seq      int64  `json:"seq"`
	Author   string `json:"author"`
	Text     string `json:"text"`
	Personal bool   `json:"personal"`
	ThreadID *int64 `json:"thread_id"`
}

const visibleMessage = "m.deleted_at IS NULL AND (m.expires_at IS NULL OR m.expires_at>now())"
const compactSelect = `SELECT m.id,m.chat_id,m.seq,coalesce(nullif(k.alias,''),u.name),
 left(coalesce(nullif(m.body,''),f.name,'Вложение'),160)`
const compactFrom = ` FROM messages m JOIN users u ON u.id=m.sender_id
 LEFT JOIN contacts k ON k.owner_id=$1 AND k.user_id=u.id
 LEFT JOIN files f ON f.id=m.file_id `

func collectCompact(w http.ResponseWriter, rows pgx.Rows, err error) error {
	if err != nil {
		return err
	}
	items, err := pgx.CollectRows(rows, pgx.RowToStructByPos[compactMessage])
	if err != nil {
		return err
	}
	jsonOut(w, 200, items)
	return nil
}
func (s *server) searchMessages(w http.ResponseWriter, r *http.Request, a session) error {
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	id := number(r.URL.Query().Get("chat_id"))
	if q == "" || len(q) > 500 {
		return bad
	}
	if id != 0 {
		if _, _, err := membership(r.Context(), s.db, id, a.User); err != nil {
			return err
		}
	}
	rows, err := s.db.Query(r.Context(), compactSelect+", false, m.thread_id"+compactFrom+`
 JOIN chat_members cm ON cm.chat_id=m.chat_id AND cm.user_id=$1 WHERE `+visibleMessage+`
 AND ($2::bigint=0 OR m.chat_id=$2) AND ($4::bigint=0 OR m.id<$4)
 AND (to_tsvector('russian',m.body) @@ plainto_tsquery('russian',$3)
 OR to_tsvector('russian',m.body) @@ (SELECT string_agg(quote_literal(CASE WHEN word ~ '^[а-яё]{6,}$' THEN left(word,length(word)-2) ELSE word END) || CASE WHEN word ~ '^[а-яё]{6,}$' THEN ':*' ELSE '' END,' & ')::tsquery FROM unnest(tsvector_to_array(to_tsvector('russian',$3))) word)
 OR strpos(lower(coalesce(f.name,'')),lower($3))>0)
 ORDER BY m.id DESC LIMIT 50`, a.User, id, q, number(r.URL.Query().Get("before_id")))
	return collectCompact(w, rows, err)
}
func (s *server) aroundMessage(w http.ResponseWriter, r *http.Request, a session) error {
	ctx := r.Context()
	chatID, messageID := pathID(r, "id"), pathID(r, "messageId")
	tx, err := s.db.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, _, err = membership(ctx, tx, chatID, a.User); err != nil {
		return err
	}
	var seq int64
	if err = tx.QueryRow(ctx, "SELECT m.seq FROM messages m WHERE m.chat_id=$1 AND m.id=$2 AND "+visibleMessage, chatID, messageID).Scan(&seq); err != nil {
		return err
	}
	rows, err := tx.Query(ctx, messageSelect+` WHERE m.chat_id=$1 AND m.seq BETWEEN greatest(1,$2-24) AND $2+25
 AND m.seq>(SELECT history_cleared_seq FROM chats WHERE id=$1) AND m.thread_id IS NOT DISTINCT FROM (SELECT thread_id FROM messages WHERE id=$3)
 AND (m.expires_at IS NULL OR m.expires_at>now()) ORDER BY m.seq`, chatID, seq, messageID)
	if err != nil {
		return err
	}
	items, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (message, error) { return scanMessage(row) })
	if err != nil {
		return err
	}
	jsonOut(w, 200, map[string]any{"items": items})
	return nil
}
func (s *server) messageAccess(ctx context.Context, id, uid int64) (int64, string, string, error) {
	var chatID int64
	var kind, role string
	err := s.db.QueryRow(ctx, `SELECT m.chat_id,c.kind,member.role FROM messages m JOIN chats c ON c.id=m.chat_id
 JOIN chat_members member ON member.chat_id=m.chat_id AND member.user_id=$2
 WHERE m.id=$1 AND `+visibleMessage, id, uid).Scan(&chatID, &kind, &role)
	if errors.Is(err, pgx.ErrNoRows) {
		err = forbidden
	}
	return chatID, kind, role, err
}

func (s *server) pins(w http.ResponseWriter, r *http.Request, a session) error {
	id := pathID(r, "id")
	if _, _, err := membership(r.Context(), s.db, id, a.User); err != nil {
		return err
	}
	rows, err := s.db.Query(r.Context(), compactSelect+", p.user_id IS NOT NULL, m.thread_id"+compactFrom+`
 JOIN message_pins p ON p.message_id=m.id WHERE m.chat_id=$2 AND (p.user_id IS NULL OR p.user_id=$1)
 AND `+visibleMessage+` AND (coalesce($3,'')='' OR strpos(lower(u.name||' '||coalesce(k.alias,'')||' '||m.body||' '||coalesce(f.name,'')),lower($3))>0)
 ORDER BY m.seq,p.id`, a.User, id, r.URL.Query().Get("q"))
	return collectCompact(w, rows, err)
}
func (s *server) pin(remove bool) endpoint {
	return func(w http.ResponseWriter, r *http.Request, a session) error {
		ctx := r.Context()
		id := pathID(r, "id")
		chatID, kind, role, err := s.messageAccess(ctx, id, a.User)
		if err != nil {
			return err
		}
		personal := r.URL.Query().Get("scope") == "personal"
		if personal && kind != "private" || !personal && kind != "private" && role == "member" {
			return forbidden
		}
		var uid *int64
		if personal {
			uid = &a.User
		}
		tx, err := s.db.Begin(ctx)
		if err != nil {
			return err
		}
		defer tx.Rollback(ctx)
		if remove {
			_, err = tx.Exec(ctx, `DELETE FROM message_pins WHERE chat_id=$1 AND user_id IS NOT DISTINCT FROM $2::bigint AND message_id=$3`, chatID, uid, id)
		} else {
			if _, err = tx.Exec(ctx, `INSERT INTO message_pins(chat_id,user_id,message_id) VALUES ($1,$2,$3) ON CONFLICT DO NOTHING`, chatID, uid, id); err != nil {
				return err
			}
			_, err = tx.Exec(ctx, `DELETE FROM message_pins WHERE id IN (SELECT id FROM message_pins WHERE chat_id=$1
      AND user_id IS NOT DISTINCT FROM $2::bigint ORDER BY id DESC OFFSET 50)`, chatID, uid)
		}
		if err != nil {
			return err
		}
		if err = tx.Commit(ctx); err != nil {
			return err
		}
		if personal {
			s.publish([]int64{a.User}, chatID, "pins.updated", nil)
		} else {
			s.emit(chatID, "pins.updated", nil)
		}
		w.WriteHeader(204)
		return nil
	}
}

var emojis = map[string]bool{"👍": true, "❤️": true, "😂": true, "😮": true, "😢": true, "🔥": true, "🎉": true}

func (s *server) react(remove bool) endpoint {
	return func(w http.ResponseWriter, r *http.Request, a session) error {
		ctx := r.Context()
		id := pathID(r, "id")
		chatID, _, _, err := s.messageAccess(ctx, id, a.User)
		if err != nil {
			return err
		}
		deny, err := blocked(ctx, s.db, chatID)
		if err != nil {
			return err
		}
		if deny {
			return forbidden
		}
		var in struct{ Emoji string }
		if err = readJSON(w, r, &in); err != nil {
			return err
		}
		if !emojis[in.Emoji] {
			return bad
		}
		if remove {
			_, err = s.db.Exec(ctx, "DELETE FROM reactions WHERE message_id=$1 AND user_id=$2 AND emoji=$3", id, a.User, in.Emoji)
		} else {
			_, err = s.db.Exec(ctx, "INSERT INTO reactions VALUES ($1,$2,$3) ON CONFLICT DO NOTHING", id, a.User, in.Emoji)
		}
		if err != nil {
			return err
		}
		s.emit(chatID, "reactions.updated", map[string]int64{"message_id": id})
		w.WriteHeader(204)
		return nil
	}
}
func (s *server) reactions(w http.ResponseWriter, r *http.Request, a session) error {
	id := pathID(r, "id")
	if _, _, err := membership(r.Context(), s.db, id, a.User); err != nil {
		return err
	}
	type item struct {
		MessageID int64  `json:"message_id"`
		Emoji     string `json:"emoji"`
		Count     int    `json:"count"`
		Mine      bool   `json:"mine"`
	}
	rows, err := s.db.Query(r.Context(), `SELECT x.message_id,x.emoji,count(*),bool_or(x.user_id=$2)
 FROM reactions x JOIN messages m ON m.id=x.message_id WHERE m.chat_id=$1 AND `+visibleMessage+`
 AND m.seq BETWEEN $3 AND $4 GROUP BY x.message_id,x.emoji ORDER BY x.message_id,x.emoji`, id, a.User,
		number(r.URL.Query().Get("from")), number(r.URL.Query().Get("to")))
	if err != nil {
		return err
	}
	items, err := pgx.CollectRows(rows, pgx.RowToStructByPos[item])
	if err != nil {
		return err
	}
	jsonOut(w, 200, items)
	return nil
}
func (s *server) clearHistory(w http.ResponseWriter, r *http.Request, a session) error {
	var in struct{ Confirm bool }
	if err := readJSON(w, r, &in); err != nil {
		return err
	}
	if !in.Confirm {
		return bad
	}
	ctx := r.Context()
	id := pathID(r, "id")
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	kind, role, err := membership(ctx, tx, id, a.User)
	if err != nil {
		return err
	}
	if kind != "private" && role != "owner" {
		return forbidden
	}
	// Keep sequence numbers and message IDs for read receipts, quotes and idempotent sends.
	rows, err := tx.Query(ctx, `UPDATE chats SET history_cleared_seq=next_seq-1
 WHERE id=$1 OR id=(SELECT discussion_id FROM chats WHERE id=$1) RETURNING id`, id)
	if err != nil {
		return err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[int64])
	if err != nil {
		return err
	}
	if _, err = tx.Exec(ctx, "UPDATE messages SET deleted_at=coalesce(deleted_at,now()),body='',forwarded_author=NULL,version=version+1 WHERE chat_id=ANY($1) AND (deleted_at IS NULL OR forwarded_author IS NOT NULL)", ids); err != nil {
		return err
	}
	if _, err = tx.Exec(ctx, "DELETE FROM message_pins WHERE chat_id=ANY($1)", ids); err != nil {
		return err
	}
	if _, err = tx.Exec(ctx, "DELETE FROM reactions r USING messages m WHERE r.message_id=m.id AND m.chat_id=ANY($1)", ids); err != nil {
		return err
	}
	if err = tx.Commit(ctx); err != nil {
		return err
	}
	for _, chatID := range ids {
		s.emit(chatID, "history.cleared", nil)
	}
	w.WriteHeader(204)
	return nil
}
func (s *server) expireMessages() {
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	for range ticker.C {
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		s.writes.Lock()
		rows, err := s.db.Query(ctx, `WITH expired AS (UPDATE messages SET deleted_at=now(),body='',version=version+1
  WHERE deleted_at IS NULL AND expires_at<=now() RETURNING chat_id) SELECT DISTINCT chat_id FROM expired`)
		if err == nil {
			ids, err := pgx.CollectRows(rows, pgx.RowTo[int64])
			if err == nil {
				for _, id := range ids {
					s.emit(id, "history.expired", nil)
				}
			}
		}
		s.writes.Unlock()
		cancel()
	}
}
func (s *server) typing(w http.ResponseWriter, r *http.Request, a session) error {
	id := pathID(r, "id")
	kind, role, err := membership(r.Context(), s.db, id, a.User)
	if err != nil {
		return err
	}
	deny, err := blocked(r.Context(), s.db, id)
	if err != nil {
		return err
	}
	if deny || kind == "channel" && role == "member" {
		return forbidden
	}
	s.emit(id, "typing", map[string]int64{"user_id": a.User})
	w.WriteHeader(204)
	return nil
}
func (s *server) delivered(w http.ResponseWriter, r *http.Request, a session) error {
	var in struct{ Seq int64 }
	if err := readJSON(w, r, &in); err != nil {
		return err
	}
	if in.Seq < 1 {
		return bad
	}
	id := pathID(r, "id")
	tag, err := s.db.Exec(r.Context(), `UPDATE chat_members SET delivered_seq=$3 WHERE chat_id=$1 AND user_id=$2 AND delivered_seq<$3
 AND EXISTS(SELECT 1 FROM messages WHERE chat_id=$1 AND seq=$3)`, id, a.User, in.Seq)
	if err != nil {
		return err
	}
	if tag.RowsAffected() > 0 {
		s.emit(id, "receipt.updated", nil)
	}
	w.WriteHeader(204)
	return nil
}
func (s *server) receipts(w http.ResponseWriter, r *http.Request, a session) error {
	ctx := r.Context()
	id := pathID(r, "id")
	chatID, _, _, err := s.messageAccess(ctx, id, a.User)
	if err != nil {
		return err
	}
	type item struct {
		ID        int64  `json:"id"`
		Name      string `json:"name"`
		Delivered bool   `json:"delivered"`
		Read      bool   `json:"read"`
	}
	rows, err := s.db.Query(ctx, `SELECT u.id,coalesce(nullif(k.alias,''),u.name),greatest(cm.delivered_seq,cm.last_read_seq)>=m.seq,
 coalesce(cm.last_read_seq,0)>=m.seq FROM messages m JOIN chat_members cm ON cm.chat_id=m.chat_id AND cm.user_id<>m.sender_id
 JOIN users u ON u.id=cm.user_id LEFT JOIN contacts k ON k.owner_id=$3 AND k.user_id=u.id
 WHERE m.id=$1 AND m.chat_id=$2 AND m.sender_id=$3 ORDER BY u.id`, id, chatID, a.User)
	if err != nil {
		return err
	}
	items, err := pgx.CollectRows(rows, pgx.RowToStructByPos[item])
	if err != nil {
		return err
	}
	jsonOut(w, 200, items)
	return nil
}
