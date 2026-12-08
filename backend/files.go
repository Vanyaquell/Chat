package main

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"log"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	_ "golang.org/x/image/webp"
)

const maxFile = 50 << 20

var tooLarge = &failure{413, "file_too_large", "Файл превышает 50 МиБ"}
var wrongType = &failure{415, "unsupported_file", "Поддерживаются изображения, документы, аудио и видео"}

func filename(name string) string {
	name = filepath.Base(strings.ReplaceAll(name, "\\", "/"))
	name = strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || strings.ContainsRune(`<>:"/\|?*`, r) {
			return '_'
		}
		return r
	}, name))
	runes := []rune(name)
	if len(runes) > 180 {
		name = string(runes[:180])
	}
	if name == "" || name == "." || name == ".." {
		return "attachment"
	}
	return name
}
func detectFile(f *os.File, size int64, name string) (string, error) {
	var header [512]byte
	n, _ := f.ReadAt(header[:], 0)
	detected := http.DetectContentType(header[:n])
	switch detected {
	case "application/zip":
		document := map[string]struct{ part, mime string }{
			".docx": {"word/document.xml", "application/vnd.openxmlformats-officedocument.wordprocessingml.document"},
			".xlsx": {"xl/workbook.xml", "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet"},
			".pptx": {"ppt/presentation.xml", "application/vnd.openxmlformats-officedocument.presentationml.presentation"},
		}[strings.ToLower(filepath.Ext(name))]
		if document.part != "" {
			if archive, err := zip.NewReader(f, size); err == nil {
				index, content := false, false
				for _, entry := range archive.File {
					index = index || entry.Name == "[Content_Types].xml"
					content = content || entry.Name == document.part
				}
				if index && content {
					return document.mime, nil
				}
			}
		}
	case "text/plain; charset=utf-8":
		if strings.EqualFold(filepath.Ext(name), ".txt") && size <= maxFile {
			if _, err := f.Seek(0, io.SeekStart); err != nil {
				return "", err
			}
			data, err := io.ReadAll(io.LimitReader(f, maxFile+1))
			if err != nil {
				return "", err
			}
			if utf8.Valid(data) && !bytes.Contains(data, []byte{0}) {
				return "text/plain", nil
			}
		}
	case "image/jpeg", "image/png", "image/webp":
		if _, err := f.Seek(0, io.SeekStart); err != nil {
			return "", err
		}
		config, format, err := image.DecodeConfig(f)
		if err == nil && "image/"+format == detected && config.Width > 0 && config.Height > 0 &&
			int64(config.Width)*int64(config.Height) <= 40_000_000 {
			if _, err := f.Seek(0, io.SeekStart); err != nil {
				return "", err
			}
			if _, _, err := image.Decode(f); err == nil {
				return detected, nil
			}
		}
	case "audio/mpeg", "audio/wave", "audio/ogg", "video/mp4", "video/webm", "application/ogg", "image/gif":
		return detected, nil
	case "application/pdf":
		tail := make([]byte, min(size, 2048))
		_, _ = f.ReadAt(tail, size-int64(len(tail)))
		if bytes.HasPrefix(header[:n], []byte("%PDF-")) && bytes.HasSuffix(bytes.TrimSpace(tail), []byte("%%EOF")) {
			return detected, nil
		}
	}
	return "", wrongType
}

func (s *server) upload(w http.ResponseWriter, r *http.Request, a session) error {
	r.Body = http.MaxBytesReader(w, r.Body, maxFile+(64<<10))
	reader, err := r.MultipartReader()
	if err != nil {
		return bad
	}
	part, err := reader.NextPart()
	if err != nil || part.FormName() != "file" || part.FileName() == "" {
		return bad
	}
	name := filename(part.FileName())
	key := randomToken()
	path := filepath.Join(s.files, key)
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close(); _ = os.Remove(path) }()
	size, err := io.Copy(f, io.LimitReader(part, maxFile+1))
	var bound *http.MaxBytesError
	if size > maxFile || errors.As(err, &bound) {
		return tooLarge
	}
	if err != nil || size == 0 {
		return bad
	}
	if _, err = reader.NextPart(); err != io.EOF {
		if errors.As(err, &bound) {
			return tooLarge
		}
		return bad
	}
	if err = f.Sync(); err != nil {
		return err
	}
	s.uploadMu.Lock()
	defer s.uploadMu.Unlock()
	file, err := s.storeFile(r.Context(), s.db, f, name, size, a.User)
	if err != nil {
		return err
	}
	jsonOut(w, 201, file)
	return nil
}
func (s *server) download(w http.ResponseWriter, r *http.Request, a session) error {
	var key, name, typ string
	err := s.db.QueryRow(r.Context(), `SELECT f.storage_key,f.name,f.mime FROM files f
		WHERE f.id=$1 AND (EXISTS(SELECT 1 FROM messages m JOIN chat_members cm ON cm.chat_id=m.chat_id AND cm.user_id=$2
 WHERE (m.file_id=f.id OR EXISTS(SELECT 1 FROM message_files mf WHERE mf.file_id=f.id AND mf.message_id=m.id)) AND m.deleted_at IS NULL AND (m.expires_at IS NULL OR m.expires_at>now()))
 OR EXISTS(SELECT 1 FROM users u WHERE u.avatar_id=f.id)
 OR EXISTS(SELECT 1 FROM chats c WHERE c.avatar_id=f.id AND (c.public OR EXISTS(SELECT 1 FROM chat_members cm WHERE cm.chat_id=c.id AND cm.user_id=$2))))`,
		pathID(r, "id"), a.User).Scan(&key, &name, &typ)
	if errors.Is(err, pgx.ErrNoRows) {
		return forbidden
	}
	if err != nil {
		return err
	}
	f, err := os.Open(filepath.Join(s.files, key))
	if os.IsNotExist(err) {
		return missing
	}
	if err != nil {
		return err
	}
	defer f.Close()
	disposition := "inline"
	if !strings.HasPrefix(typ, "image/") && !strings.HasPrefix(typ, "audio/") && !strings.HasPrefix(typ, "video/") {
		disposition = "attachment"
	}
	w.Header().Set("Content-Type", typ)
	w.Header().Set("Content-Disposition", mime.FormatMediaType(disposition, map[string]string{"filename": name}))
	http.ServeContent(w, r, name, time.Time{}, f)
	return nil
}
func (s *server) housekeeping() {
	ticker := time.NewTicker(30 * time.Minute)
	defer ticker.Stop()
	for {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		_, _ = s.db.Exec(ctx, "DELETE FROM ws_tickets WHERE expires_at<=now()")
		_, _ = s.db.Exec(ctx, "DELETE FROM sessions WHERE expires_at<=now()")
		s.writes.Lock()
		s.uploadMu.Lock()
		s.removeOldUploads(ctx)
		rows, err := s.db.Query(ctx, `DELETE FROM files f WHERE created_at<now()-interval '1 day'
			AND NOT EXISTS(SELECT 1 FROM messages WHERE file_id=f.id)
 AND NOT EXISTS(SELECT 1 FROM message_files WHERE file_id=f.id)
 AND NOT EXISTS(SELECT 1 FROM users WHERE avatar_id=f.id)
 AND NOT EXISTS(SELECT 1 FROM chats WHERE avatar_id=f.id) RETURNING storage_key`)
		if err == nil {
			keys, e := pgx.CollectRows(rows, pgx.RowTo[string])
			if e == nil {
				for _, key := range keys {
					var exists bool
					if s.db.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM files WHERE storage_key=$1)", key).Scan(&exists) == nil && !exists {
						_ = os.Remove(filepath.Join(s.files, key))
					}
				}
			}
		} else {
			log.Printf("attachment cleanup failed (%T)", err)
		}
		s.uploadMu.Unlock()
		s.writes.Unlock()
		cancel()
		s.limits.Lock()
		for key, value := range s.attempts {
			if since().After(value.until) {
				delete(s.attempts, key)
			}
		}
		s.limits.Unlock()
		<-ticker.C
	}
}
