package main

import (
	"context"
	"errors"
	"github.com/jackc/pgx/v5"
)

func forwardSource(ctx context.Context, q queries, id, user int64) (message, error) {
	m, err := scanMessage(q.QueryRow(ctx, messageSelect+` JOIN chat_members source_member ON source_member.chat_id=m.chat_id
 AND source_member.user_id=$2 WHERE m.id=$1 AND `+visibleMessage, id, user))
	if errors.Is(err, pgx.ErrNoRows) {
		err = forbidden
	}
	return m, err
}
func validateThread(ctx context.Context, q queries, destination, user int64, thread *int64) error {
	var parent *int64
	err := q.QueryRow(ctx, "SELECT id FROM chats WHERE discussion_id=$1", destination).Scan(&parent)
	if errors.Is(err, pgx.ErrNoRows) {
		if thread == nil {
			return nil
		}
		return bad
	}
	if err != nil {
		return err
	}
	if thread == nil {
		return bad
	}
	m, err := forwardSource(ctx, q, *thread, user)
	if err != nil {
		return err
	}
	if m.ChatID != *parent {
		return forbidden
	}
	return nil
}
