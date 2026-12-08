package main

import (
	"context"
	"encoding/json"
	"log"
	"net/http"
	"time"

	"github.com/centrifugal/centrifuge"
	"github.com/jackc/pgx/v5"
)

type socketContextKey struct{}

func (s *server) socket(handler http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var token string
		if s.browserOrigin(r.Header.Get("Origin")) {
			if cookie, err := r.Cookie(cookieName); err == nil {
				token = cookie.Value
			}
		}
		handler.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), socketContextKey{}, token)))
	})
}

func (s *server) ticket(w http.ResponseWriter, r *http.Request, a session) error {
	if !a.Device {
		return forbidden
	}
	token := randomToken()
	until := since().Add(45 * time.Second)
	_, err := s.db.Exec(r.Context(), "INSERT INTO ws_tickets VALUES ($1,$2,$3)", tokenHash(token), a.ID, until)
	if err != nil {
		return err
	}
	jsonOut(w, 201, map[string]any{"ticket": token, "expires_at": until})
	return nil
}

type presenceKey struct{}

func (s *server) realtime() {
	s.online = make(map[int64]int)
	channel := func(userID int64) string { return "user:" + idString(userID) }
	s.node.OnConnecting(func(ctx context.Context, e centrifuge.ConnectEvent) (centrifuge.ConnectReply, error) {
		var a session
		var err error
		if token, _ := ctx.Value(socketContextKey{}).(string); token != "" {
			a, err = s.resolve(ctx, token, false)
		} else {
			var data struct{ Ticket string }
			if json.Unmarshal(e.Data, &data) != nil || len(data.Ticket) != 43 {
				return centrifuge.ConnectReply{}, centrifuge.DisconnectInvalidToken
			}
			err = s.db.QueryRow(ctx, `
				WITH consumed AS (
					DELETE FROM ws_tickets WHERE token_hash=$1 AND expires_at>now() RETURNING session_id
				)
				SELECT id,user_id,device,expires_at FROM sessions JOIN consumed ON id=session_id
				WHERE device AND expires_at>now()`, tokenHash(data.Ticket)).Scan(&a.ID, &a.User, &a.Device, &a.Expires)
		}
		if err != nil {
			return centrifuge.ConnectReply{}, centrifuge.DisconnectInvalidToken
		}
		return centrifuge.ConnectReply{
			Context:       context.WithValue(ctx, presenceKey{}, a.User),
			Credentials:   &centrifuge.Credentials{UserID: idString(a.ID), ExpireAt: a.Expires.Unix()},
			Subscriptions: map[string]centrifuge.SubscribeOptions{channel(a.User): {}},
		}, nil
	})
	s.node.OnConnect(func(c *centrifuge.Client) {
		// Check again after the library registers the connection so concurrent logout cannot miss it.
		s.authLock.Lock()
		defer s.authLock.Unlock()
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		var exists bool
		err := s.db.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM sessions WHERE id=$1 AND expires_at>now())", number(c.UserID())).Scan(&exists)
		if err != nil || !exists {
			c.Disconnect(centrifuge.DisconnectInvalidToken)
			return
		}
		uid, _ := c.Context().Value(presenceKey{}).(int64)
		if uid == 0 {
			return
		}
		s.presenceMu.Lock()
		s.online[uid]++
		s.presenceMu.Unlock()
		c.OnDisconnect(func(centrifuge.DisconnectEvent) {
			s.presenceMu.Lock()
			s.online[uid]--
			offline := s.online[uid] == 0
			if offline {
				delete(s.online, uid)
			}
			s.presenceMu.Unlock()
			if offline {
				ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
				defer cancel()
				_, _ = s.db.Exec(ctx, "UPDATE users SET last_seen_at=now() WHERE id=$1", uid)
			}
		})
	})
}

func (s *server) publish(ids []int64, chatID int64, kind string, data any) {
	content, err := json.Marshal(map[string]any{"id": randomToken(), "type": kind, "chat_id": chatID, "data": data})
	if err != nil {
		return
	}
	for _, id := range ids {
		if _, err := s.node.Publish("user:"+idString(id), content); err != nil {
			log.Printf("publication failed (%T)", err)
		}
	}
}
func (s *server) emit(chatID int64, kind string, data any) {
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	ids, err := s.participants(ctx, s.db, chatID)
	if err != nil {
		log.Printf("event recipients unavailable (%T)", err)
		return
	}
	s.publish(ids, chatID, kind, data)
}
func (s *server) participants(ctx context.Context, q queries, chatID int64) ([]int64, error) {
	rows, err := q.Query(ctx, "SELECT user_id FROM chat_members WHERE chat_id=$1", chatID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[int64])
}
