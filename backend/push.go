package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"time"

	webpush "github.com/SherClockHolmes/webpush-go"
	"github.com/jackc/pgx/v5"
	"golang.org/x/oauth2"
	"golang.org/x/oauth2/google"
)

type pushWork struct{ chat, sender int64 }
type pushService struct {
	jobs                                    chan pushWork
	webPublic, webPrivate, subject, project string
	googleTokens                            oauth2.TokenSource
	client                                  *http.Client
}

var firebaseProject = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{2,62}$`)

func (s *server) startPush() {
	p := &pushService{jobs: make(chan pushWork, 256), webPublic: os.Getenv("WEB_PUSH_PUBLIC_KEY"), webPrivate: os.Getenv("WEB_PUSH_PRIVATE_KEY"),
		subject: os.Getenv("WEB_PUSH_SUBJECT"), project: os.Getenv("FCM_PROJECT_ID"),
		client: &http.Client{Timeout: 7 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
	if p.subject == "" || p.webPrivate == "" {
		p.webPublic = ""
	}
	if file := os.Getenv("FCM_CREDENTIALS_FILE"); file != "" && firebaseProject.MatchString(p.project) {
		data, err := os.ReadFile(file)
		if err == nil {
			var creds *google.Credentials
			creds, err = google.CredentialsFromJSON(context.Background(), data, "https://www.googleapis.com/auth/firebase.messaging")
			if err == nil {
				p.googleTokens = creds.TokenSource
			}
		}
		if err != nil {
			log.Print("FCM disabled: credentials unavailable")
		}
	}
	s.pushes = p
	if p.webPublic != "" || p.googleTokens != nil {
		go func() {
			for job := range p.jobs {
				s.sendPush(job)
			}
		}()
	}
}
func (s *server) pushConfig(w http.ResponseWriter, _ *http.Request, _ session) error {
	jsonOut(w, 200, map[string]any{"web_public_key": s.pushes.webPublic, "android": s.pushes.googleTokens != nil})
	return nil
}
func webEndpoint(value string) bool {
	u, err := url.Parse(value)
	if err != nil || u.Scheme != "https" || u.User != nil || u.Port() != "" || len(value) > 2048 {
		return false
	}
	host := strings.ToLower(u.Hostname())
	return host == "fcm.googleapis.com" || host == "updates.push.services.mozilla.com" ||
		host == "web.push.apple.com" || strings.HasSuffix(host, ".notify.windows.com")
}
func validPushKey(input string, size int) bool {
	bytes, err := base64.RawURLEncoding.DecodeString(input)
	return err == nil && len(bytes) == size
}
func (s *server) savePush(w http.ResponseWriter, r *http.Request, a session) error {
	var in struct{ Kind, Endpoint, Auth, P256DH string }
	if err := readJSON(w, r, &in); err != nil {
		return err
	}
	switch in.Kind {
	case "web":
		if a.Device || s.pushes.webPublic == "" || !webEndpoint(in.Endpoint) || !validPushKey(in.Auth, 16) || !validPushKey(in.P256DH, 65) {
			return bad
		}
	case "fcm":
		if !a.Device || s.pushes.googleTokens == nil || len(in.Endpoint) < 20 || len(in.Endpoint) > 512 ||
			strings.ContainsAny(in.Endpoint, " \t\r\n") {
			return bad
		}
	default:
		return bad
	}
	s.authLock.Lock()
	defer s.authLock.Unlock()
	ctx := r.Context()
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err = tx.Exec(ctx, "DELETE FROM push_subscriptions WHERE kind=$1 AND endpoint=$2 AND session_id<>$3", in.Kind, in.Endpoint, a.ID); err != nil {
		return err
	}
	if _, err = tx.Exec(ctx, `INSERT INTO push_subscriptions VALUES ($1,$2,$3,$4,$5)
 ON CONFLICT(session_id,kind) DO UPDATE SET endpoint=excluded.endpoint,auth=excluded.auth,p256dh=excluded.p256dh`,
		a.ID, in.Kind, in.Endpoint, in.Auth, in.P256DH); err != nil {
		return err
	}
	if err = tx.Commit(ctx); err != nil {
		return err
	}
	w.WriteHeader(204)
	return nil
}
func (s *server) deletePush(w http.ResponseWriter, r *http.Request, a session) error {
	if _, err := s.db.Exec(r.Context(), "DELETE FROM push_subscriptions WHERE session_id=$1", a.ID); err != nil {
		return err
	}
	w.WriteHeader(204)
	return nil
}
func (s *server) enqueuePush(chat, sender int64) {
	p := s.pushes
	if p == nil || p.webPublic == "" && p.googleTokens == nil {
		return
	}
	select {
	case p.jobs <- pushWork{chat, sender}:
	default:
	}
}
func (s *server) sendPush(job pushWork) {
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	type candidate struct {
		Session                   int64
		Kind, Endpoint, Auth, Key string
	}
	rows, err := s.db.Query(ctx, `SELECT p.session_id,p.kind,p.endpoint,coalesce(p.auth,''),coalesce(p.p256dh,'')
 FROM push_subscriptions p JOIN sessions sn ON sn.id=p.session_id JOIN chat_members member ON member.user_id=sn.user_id
 LEFT JOIN chat_settings k ON k.chat_id=member.chat_id AND k.user_id=sn.user_id
 WHERE member.chat_id=$1 AND sn.user_id<>$2 AND sn.expires_at>now() AND NOT coalesce(k.muted,false)`, job.chat, job.sender)
	if err != nil {
		return
	}
	items, err := pgx.CollectRows(rows, pgx.RowToStructByPos[candidate])
	if err != nil {
		return
	}
	p := s.pushes
	for _, item := range items {
		var status int
		if item.Kind == "web" && p.webPublic != "" && webEndpoint(item.Endpoint) {
			payload, _ := json.Marshal(map[string]any{"chatId": job.chat})
			response, err := webpush.SendNotificationWithContext(ctx, payload, &webpush.Subscription{Endpoint: item.Endpoint, Keys: webpush.Keys{Auth: item.Auth, P256dh: item.Key}},
				&webpush.Options{HTTPClient: p.client, Subscriber: p.subject, VAPIDPublicKey: p.webPublic, VAPIDPrivateKey: p.webPrivate, TTL: 120})
			if err == nil {
				status = response.StatusCode
				response.Body.Close()
			}
		} else if item.Kind == "fcm" && p.googleTokens != nil {
			status = p.sendFCM(ctx, item.Endpoint, job.chat)
		}
		if status == 404 || status == 410 {
			_, _ = s.db.Exec(ctx, "DELETE FROM push_subscriptions WHERE session_id=$1 AND kind=$2 AND endpoint=$3", item.Session, item.Kind, item.Endpoint)
		}
	}
}
func (p *pushService) sendFCM(ctx context.Context, token string, chatID int64) int {
	oauth, err := p.googleTokens.Token()
	if err != nil {
		return 0
	}
	payload := map[string]any{"message": map[string]any{
		"token": token, "data": map[string]string{"chatId": idString(chatID)},
		"notification": map[string]string{"title": "Чат", "body": "Новое сообщение"},
		"android":      map[string]string{"ttl": "120s"},
	}}
	body, _ := json.Marshal(payload)
	req, err := http.NewRequestWithContext(ctx, "POST", fmt.Sprintf("https://fcm.googleapis.com/v1/projects/%s/messages:send", p.project), bytes.NewReader(body))
	if err != nil {
		return 0
	}
	oauth.SetAuthHeader(req)
	req.Header.Set("Content-Type", "application/json")
	r, err := p.client.Do(req)
	if err != nil {
		return 0
	}
	defer r.Body.Close()
	if r.StatusCode == 404 {
		value, _ := io.ReadAll(io.LimitReader(r.Body, 8192))
		if !bytes.Contains(value, []byte("UNREGISTERED")) {
			return 0
		}
	}
	return r.StatusCode
}
