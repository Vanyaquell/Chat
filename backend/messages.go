package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
)

type attachment struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
	Size int64  `json:"size"`
	MIME string `json:"mime"`
}
type quotation struct {
	ID       int64  `json:"id"`
	Author   string `json:"author"`
	SenderID *int64 `json:"sender_id"`
	Text     string `json:"text"`
	Deleted  bool   `json:"deleted"`
	Version  int64  `json:"version"`
}
type message struct {
	ID        int64        `json:"id"`
	ChatID    int64        `json:"chat_id"`
	SenderID  int64        `json:"sender_id"`
	Author    string       `json:"author"`
	Seq       int64        `json:"seq"`
	ClientID  string       `json:"client_message_id"`
	Body      string       `json:"text"`
	Version   int64        `json:"version"`
	Created   time.Time    `json:"created_at"`
	Edited    *time.Time   `json:"edited_at"`
	Deleted   *time.Time   `json:"deleted_at"`
	Reply     *quotation   `json:"reply"`
	File      *attachment  `json:"file"`
	Files     []attachment `json:"files"`
	Forwarded *string      `json:"forwarded_author"`
	Expires   *time.Time   `json:"expires_at"`
	ThreadID  *int64       `json:"thread_id"`
}

const messageSelect = `
SELECT m.id,m.chat_id,m.sender_id,u.name,m.seq,m.client_message_id::text,
	CASE WHEN m.deleted_at IS NULL AND (m.expires_at IS NULL OR m.expires_at>now()) THEN m.body ELSE '' END,
	m.version,m.created_at,m.edited_at,m.deleted_at,
	r.id,ru.name,r.sender_id,CASE WHEN r.deleted_at IS NULL AND (r.expires_at IS NULL OR r.expires_at>now()) THEN left(COALESCE(NULLIF(r.body,''),rf.name,''),120) ELSE '' END,
	(r.deleted_at IS NOT NULL OR coalesce(r.expires_at<=now(),false)),COALESCE(r.version,0),f.id,f.name,f.size,f.mime,
 coalesce((SELECT jsonb_agg(jsonb_build_object('id',x.id,'name',x.name,'size',x.size,'mime',x.mime) ORDER BY mf.position) FROM message_files mf JOIN files x ON x.id=mf.file_id WHERE mf.message_id=m.id AND m.deleted_at IS NULL AND (m.expires_at IS NULL OR m.expires_at>now())), '[]'),
 m.forwarded_author,m.expires_at,m.thread_id
FROM messages m JOIN users u ON u.id=m.sender_id
LEFT JOIN messages r ON r.id=m.reply_id AND m.deleted_at IS NULL
LEFT JOIN users ru ON ru.id=r.sender_id
LEFT JOIN files rf ON rf.id=r.file_id AND r.deleted_at IS NULL
LEFT JOIN files f ON f.id=m.file_id AND m.deleted_at IS NULL AND (m.expires_at IS NULL OR m.expires_at>now())`

func scanMessage(row pgx.Row) (message, error) {
	var m message
	var q quotation
	var f attachment
	var rid, fid *int64
	var author, name, mime *string
	var size *int64
	var files []byte
	err := row.Scan(&m.ID, &m.ChatID, &m.SenderID, &m.Author, &m.Seq, &m.ClientID, &m.Body, &m.Version, &m.Created, &m.Edited, &m.Deleted,
		&rid, &author, &q.SenderID, &q.Text, &q.Deleted, &q.Version, &fid, &name, &size, &mime, &files, &m.Forwarded, &m.Expires, &m.ThreadID)
	if err != nil {
		return m, err
	}
	if err := json.Unmarshal(files, &m.Files); err != nil {
		return m, err
	}
	if rid != nil {
		q.ID, q.Author = *rid, *author
		m.Reply = &q
	}
	if fid != nil {
		f.ID, f.Name, f.Size, f.MIME = *fid, *name, *size, *mime
		m.File = &f
		m.Files = append([]attachment{f}, m.Files...)
	}
	return m, nil
}
func loadMessage(ctx context.Context, q queries, id int64) (message, error) {
	return scanMessage(q.QueryRow(ctx, messageSelect+" WHERE m.id=$1", id))
}
func (s *server) history(w http.ResponseWriter, r *http.Request, a session) error {
	query := r.URL.Query()
	limit := 50
	if query.Has("limit") {
		limit = int(number(query.Get("limit")))
		if limit < 1 || limit > 50 {
			return bad
		}
	}
	before, after := number(query.Get("before_seq")), number(query.Get("after_seq"))
	if (query.Has("before_seq") && before < 1) || (query.Has("after_seq") && after < 0) ||
		(query.Has("before_seq") && query.Has("after_seq")) {
		return bad
	}
	if query.Has("after_seq") && query.Get("after_seq") != "0" && after == 0 {
		return bad
	}
	ctx, id := r.Context(), pathID(r, "id")
	thread := number(query.Get("thread_id"))
	tx, err := s.db.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, _, err = membership(ctx, tx, id, a.User); err != nil {
		return err
	}
	var cleared int64
	if err = tx.QueryRow(ctx, "SELECT history_cleared_seq FROM chats WHERE id=$1", id).Scan(&cleared); err != nil {
		return err
	}
	filter := messageSelect + " WHERE m.chat_id=$1 AND m.thread_id IS NOT DISTINCT FROM nullif($4::bigint,0) AND (m.expires_at IS NULL OR m.expires_at>now()) AND m.seq>$5"
	sql := filter + " AND ($2::bigint=0 OR m.seq<$2) ORDER BY m.seq DESC LIMIT $3"
	if query.Has("after_seq") {
		sql = filter + " AND m.seq>$2 ORDER BY m.seq LIMIT $3"
		before = after
	}
	rows, err := tx.Query(ctx, sql, id, before, limit+1, thread, cleared)
	if err != nil {
		return err
	}
	items, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (message, error) { return scanMessage(row) })
	if err != nil {
		return err
	}
	more := len(items) > limit
	if more {
		items = items[:limit]
	}
	if !query.Has("after_seq") {
		slices.Reverse(items)
	}
	var prev, next *int64
	if more && query.Has("after_seq") {
		next = &items[len(items)-1].Seq
	}
	if more && !query.Has("after_seq") {
		prev = &items[0].Seq
	}
	jsonOut(w, 200, map[string]any{"items": items, "before_seq": prev, "after_seq": next, "history_cleared_seq": cleared})
	return nil
}

var uuidPattern = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

func validText(text string) bool {
	return utf8.RuneCountInString(text) <= 4000 && !strings.ContainsRune(text, 0)
}

func (s *server) send(w http.ResponseWriter, r *http.Request, a session) error {
	var input struct {
		ClientID  string `json:"client_message_id"`
		Text      string
		ReplyID   *int64  `json:"reply_id"`
		FileID    *int64  `json:"file_id"`
		FileIDs   []int64 `json:"file_ids"`
		ForwardID *int64  `json:"forward_id"`
		ThreadID  *int64  `json:"thread_id"`
	}
	if err := readJSON(w, r, &input); err != nil {
		return err
	}
	input.Text = strings.TrimSpace(input.Text)
	if !uuidPattern.MatchString(input.ClientID) || !validText(input.Text) || len(input.FileIDs) > 10 || (input.Text == "" && input.FileID == nil && len(input.FileIDs) == 0 && input.ForwardID == nil) {
		return bad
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
	deny, err := blocked(ctx, tx, id)
	if err != nil {
		return err
	}
	if deny || kind == "channel" && role == "member" {
		return forbidden
	}
	if err = validateThread(ctx, tx, id, a.User, input.ThreadID); err != nil {
		return err
	}
	var seq, msgID int64
	if err = tx.QueryRow(ctx, "SELECT next_seq FROM chats WHERE id=$1 FOR UPDATE", id).Scan(&seq); err != nil {
		return err
	}
	err = tx.QueryRow(ctx, "SELECT id FROM messages WHERE chat_id=$1 AND sender_id=$2 AND client_message_id=$3", id, a.User, input.ClientID).Scan(&msgID)
	if err == nil {
		m, err := loadMessage(ctx, tx, msgID)
		if err == nil {
			jsonOut(w, 200, m)
		}
		return err
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	if input.ReplyID != nil {
		var exists bool
		err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM messages m JOIN chats c ON c.id=m.chat_id
 WHERE m.chat_id=$1 AND m.id=$2 AND m.thread_id IS NOT DISTINCT FROM $3::bigint AND m.seq>c.history_cleared_seq)`, id, *input.ReplyID, input.ThreadID).Scan(&exists)
		if err != nil {
			return err
		}
		if !exists {
			return bad
		}
	}
	if input.FileID != nil && len(input.FileIDs) > 0 {
		return bad
	}
	if input.FileID != nil {
		input.FileIDs = []int64{*input.FileID}
	}
	if input.ForwardID != nil && len(input.FileIDs) > 0 {
		return bad
	}
	for i, fid := range input.FileIDs {
		if slices.Contains(input.FileIDs[:i], fid) {
			return bad
		}
		var checked int64
		err = tx.QueryRow(ctx, `SELECT id FROM files WHERE id=$1 AND owner_id=$2 AND created_at>now()-interval '1 day'
			AND NOT EXISTS(SELECT 1 FROM messages WHERE file_id=$1) AND NOT EXISTS(SELECT 1 FROM message_files WHERE file_id=$1) FOR UPDATE`, fid, a.User).Scan(&checked)
		if errors.Is(err, pgx.ErrNoRows) {
			return &failure{409, "attachment_unavailable", "Вложение недоступно. Загрузите файл снова."}
		}
		if err != nil {
			return err
		}
	}
	var forwarded *string
	if input.ForwardID != nil {
		source, err := forwardSource(ctx, tx, *input.ForwardID, a.User)
		if err != nil {
			return err
		}
		input.Text = source.Body
		name := source.Author
		if source.Forwarded != nil {
			name = *source.Forwarded
		}
		forwarded = &name
		for _, file := range source.Files {
			var copyID int64
			if err = tx.QueryRow(ctx, `INSERT INTO files(owner_id,storage_key,name,size,mime,sha256)
 SELECT $1,storage_key,name,size,mime,sha256 FROM files WHERE id=$2 RETURNING id`, a.User, file.ID).Scan(&copyID); err != nil {
				return err
			}
			input.FileIDs = append(input.FileIDs, copyID)
		}
	}
	var primary *int64
	if input.ForwardID == nil && len(input.FileIDs) > 0 {
		primary = &input.FileIDs[0]
		input.FileIDs = input.FileIDs[1:]
	}
	err = tx.QueryRow(ctx, `INSERT INTO messages(chat_id,sender_id,seq,client_message_id,body,reply_id,file_id,forwarded_author,thread_id,expires_at)
 VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,(SELECT now()+make_interval(secs=>nullif(disappearing_seconds,0)) FROM chats WHERE id=$1)) RETURNING id`, id, a.User, seq, input.ClientID, input.Text, input.ReplyID, primary, forwarded, input.ThreadID).Scan(&msgID)
	if err != nil {
		return err
	}
	for position, fid := range input.FileIDs {
		if _, err = tx.Exec(ctx, "INSERT INTO message_files VALUES ($1,$2,$3)", msgID, fid, position); err != nil {
			return err
		}
	}
	if _, err = tx.Exec(ctx, "UPDATE chats SET next_seq=next_seq+1 WHERE id=$1", id); err != nil {
		return err
	}
	m, err := loadMessage(ctx, tx, msgID)
	if err != nil {
		return err
	}
	if err = tx.Commit(ctx); err != nil {
		return err
	}
	s.emit(id, "message.created", messageEvent(m))
	s.enqueuePush(id, a.User)
	jsonOut(w, 201, m)
	return nil
}

func messageEvent(m message) map[string]int64 {
	return map[string]int64{"message_id": m.ID, "seq": m.Seq, "version": m.Version, "sender_id": m.SenderID}
}

func (s *server) changeMessage(remove bool) endpoint {
	return func(w http.ResponseWriter, r *http.Request, a session) error {
		ctx, id := r.Context(), pathID(r, "id")
		var input struct{ Text string }
		if !remove {
			if err := readJSON(w, r, &input); err != nil {
				return err
			}
			input.Text = strings.TrimSpace(input.Text)
			if !validText(input.Text) {
				return bad
			}
		}
		tx, err := s.db.Begin(ctx)
		if err != nil {
			return err
		}
		defer tx.Rollback(ctx)
		var chatID int64
		var fileID *int64
		var deleted *time.Time
		err = tx.QueryRow(ctx, `SELECT m.chat_id,m.file_id,m.deleted_at FROM messages m
			JOIN chat_members cm ON cm.chat_id=m.chat_id AND cm.user_id=$2
			WHERE m.id=$1 AND m.sender_id=$2 AND (m.expires_at IS NULL OR m.expires_at>now()) FOR UPDATE OF m`, id, a.User).Scan(&chatID, &fileID, &deleted)
		if errors.Is(err, pgx.ErrNoRows) {
			return forbidden
		}
		if err != nil {
			return err
		}
		if deleted != nil {
			if !remove {
				return missing
			}
			w.WriteHeader(204)
			return nil
		}
		var kind string
		if remove {
			kind = "message.deleted"
			_, err = tx.Exec(ctx, "UPDATE messages SET body='',deleted_at=now(),version=version+1 WHERE id=$1", id)
		} else {
			kind = "message.updated"
			if input.Text == "" && fileID == nil {
				return bad
			}
			_, err = tx.Exec(ctx, "UPDATE messages SET body=$2,edited_at=now(),version=version+1 WHERE id=$1", id, input.Text)
		}
		if err != nil {
			return err
		}
		m, err := loadMessage(ctx, tx, id)
		if err != nil {
			return err
		}
		if err = tx.Commit(ctx); err != nil {
			return err
		}
		s.emit(chatID, kind, messageEvent(m))
		if remove {
			w.WriteHeader(204)
		} else {
			jsonOut(w, 200, m)
		}
		return nil
	}
}

func (s *server) read(w http.ResponseWriter, r *http.Request, a session) error {
	var input struct{ Seq int64 }
	if err := readJSON(w, r, &input); err != nil {
		return err
	}
	ctx, id := r.Context(), pathID(r, "id")
	if _, _, err := membership(ctx, s.db, id, a.User); err != nil {
		return err
	}
	var exists bool
	err := s.db.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM messages WHERE chat_id=$1 AND seq=$2)", id, input.Seq).Scan(&exists)
	if err != nil {
		return err
	}
	if !exists {
		return bad
	}
	tag, err := s.db.Exec(ctx, `UPDATE chat_members SET last_read_seq=$3 WHERE chat_id=$1 AND user_id=$2 AND COALESCE(last_read_seq,0)<$3`, id, a.User, input.Seq)
	if err != nil {
		return err
	}
	if tag.RowsAffected() > 0 {
		s.emit(id, "receipt.updated", map[string]int64{"user_id": a.User, "seq": input.Seq})
	}
	w.WriteHeader(204)
	return nil
}
