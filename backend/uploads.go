package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

const chunkSize = 2 << 20

type uploadState struct {
	ID     string      `json:"id"`
	Size   int64       `json:"size"`
	Offset int64       `json:"offset"`
	File   *attachment `json:"file"`
}

func (s *server) beginUpload(w http.ResponseWriter, r *http.Request, a session) error {
	var in struct {
		Name string
		Size int64
	}
	if err := readJSON(w, r, &in); err != nil {
		return err
	}
	if strings.TrimSpace(in.Name) == "" || in.Size < 1 {
		return bad
	}
	if in.Size > maxFile {
		return tooLarge
	}
	id := randomToken()
	tag, err := s.db.Exec(r.Context(), `INSERT INTO upload_parts(id,owner_id,name,size)
 SELECT $1,$2,$3,$4 WHERE (SELECT count(*) FROM upload_parts WHERE owner_id=$2 AND completed_file_id IS NULL)<40`, id, a.User, filename(in.Name), in.Size)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return &failure{429, "too_many_uploads", "Завершите начатые загрузки"}
	}
	jsonOut(w, 201, uploadState{ID: id, Size: in.Size})
	return nil
}
func uploadRecord(ctx context.Context, q queries, id string, user int64, lock bool) (uploadState, string, error) {
	var state uploadState
	var name string
	var completed *int64
	sql := "SELECT id,size,offset_bytes,name,completed_file_id FROM upload_parts WHERE id=$1 AND owner_id=$2"
	if lock {
		sql += " FOR UPDATE"
	}
	err := q.QueryRow(ctx, sql, id, user).Scan(&state.ID, &state.Size, &state.Offset, &name, &completed)
	if err == nil && completed != nil {
		state.File = &attachment{ID: *completed}
		err = q.QueryRow(ctx, "SELECT name,size,mime FROM files WHERE id=$1", *completed).Scan(&state.File.Name, &state.File.Size, &state.File.MIME)
	}
	return state, name, err
}
func (s *server) uploadStatus(w http.ResponseWriter, r *http.Request, a session) error {
	state, _, err := uploadRecord(r.Context(), s.db, r.PathValue("uploadId"), a.User, false)
	if err != nil {
		return err
	}
	jsonOut(w, 200, state)
	return nil
}
func (s *server) appendUpload(w http.ResponseWriter, r *http.Request, a session) error {
	offset := number(r.URL.Query().Get("offset"))
	if r.URL.Query().Get("offset") != idString(offset) || offset < 0 {
		return bad
	}
	// Read first so a slow request does not hold a database lock.
	chunk, err := io.ReadAll(http.MaxBytesReader(w, r.Body, chunkSize))
	if err != nil || len(chunk) == 0 || len(chunk) > chunkSize {
		return bad
	}
	s.uploadMu.Lock()
	defer s.uploadMu.Unlock()
	ctx := r.Context()
	id := r.PathValue("uploadId")
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	state, name, err := uploadRecord(ctx, tx, id, a.User, true)
	if err != nil {
		return err
	}
	if state.File != nil {
		jsonOut(w, 200, state)
		return nil
	}
	if state.Offset != offset {
		return &failure{409, "upload_offset", "Позиция загрузки изменилась"}
	}
	next := offset + int64(len(chunk))
	if next > state.Size {
		return tooLarge
	}
	path := filepath.Join(s.files, "part-"+state.ID)
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	defer f.Close()
	if _, err = f.WriteAt(chunk, offset); err != nil {
		return err
	}
	if err = f.Sync(); err != nil {
		return err
	}
	if next == state.Size {
		if err = f.Truncate(state.Size); err != nil {
			return err
		}
		state.File, err = s.storeFile(ctx, tx, f, name, state.Size, a.User)
		if err != nil {
			return err
		}
	}
	var completed *int64
	if state.File != nil {
		completed = &state.File.ID
	}
	if _, err = tx.Exec(ctx, "UPDATE upload_parts SET offset_bytes=$2,completed_file_id=$3 WHERE id=$1", id, next, completed); err != nil {
		return err
	}
	if err = tx.Commit(ctx); err != nil {
		return err
	}
	if completed != nil {
		f.Close()
		_ = os.Remove(path)
	}
	state.Offset = next
	jsonOut(w, 200, state)
	return nil
}
func (s *server) storeFile(ctx context.Context, q queries, f *os.File, name string, size, user int64) (*attachment, error) {
	typ, err := detectFile(f, size, name)
	if err != nil {
		return nil, err
	}
	if _, err = f.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}
	candidate, err := os.CreateTemp(s.files, "candidate-")
	if err != nil {
		return nil, err
	}
	defer os.Remove(candidate.Name())
	defer candidate.Close()
	digest := sha256.New()
	if _, err = io.Copy(io.MultiWriter(digest, candidate), f); err != nil {
		return nil, err
	}
	hash := digest.Sum(nil)
	key := "sha256-" + hex.EncodeToString(hash)
	if err = candidate.Sync(); err != nil {
		return nil, err
	}
	if err = candidate.Close(); err != nil {
		return nil, err
	}
	if err = os.Link(candidate.Name(), filepath.Join(s.files, key)); err != nil && !errors.Is(err, os.ErrExist) {
		return nil, err
	}
	file := &attachment{Name: name, Size: size, MIME: typ}
	err = q.QueryRow(ctx, `INSERT INTO files(owner_id,storage_key,name,size,mime,sha256) VALUES ($1,$2,$3,$4,$5,$6) RETURNING id`,
		user, key, name, size, typ, hash).Scan(&file.ID)
	return file, err
}
func (s *server) gallery(w http.ResponseWriter, r *http.Request, a session) error {
	id := pathID(r, "id")
	if _, _, err := membership(r.Context(), s.db, id, a.User); err != nil {
		return err
	}
	rows, err := s.db.Query(r.Context(), `SELECT f.id,f.name,f.size,f.mime FROM messages m
 JOIN LATERAL (SELECT m.file_id AS id UNION SELECT file_id FROM message_files WHERE message_id=m.id) x ON true
 JOIN files f ON f.id=x.id WHERE m.chat_id=$1 AND `+visibleMessage+` ORDER BY m.seq DESC,f.id LIMIT 100`, id)
	if err != nil {
		return err
	}
	items, err := pgx.CollectRows(rows, pgx.RowToStructByPos[attachment])
	if err != nil {
		return err
	}
	jsonOut(w, 200, items)
	return nil
}
func (s *server) removeOldUploads(ctx context.Context) {
	rows, err := s.db.Query(ctx, "DELETE FROM upload_parts WHERE created_at<now()-interval '1 day' RETURNING id")
	if err != nil {
		return
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return
	}
	for _, id := range ids {
		_ = os.Remove(filepath.Join(s.files, "part-"+id))
	}
	_, _ = s.db.Exec(ctx, "DELETE FROM invitations WHERE expires_at<=$1", time.Now())
}
