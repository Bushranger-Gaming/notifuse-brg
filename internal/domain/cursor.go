package domain

import (
	"encoding/base64"
	"errors"
	"strings"
	"time"
)

// ErrInvalidCursor is a page cursor that is not one this API handed out. It is the caller's
// mistake: a 400, never a server error.
var ErrInvalidCursor = errors.New("invalid cursor: send next_cursor back exactly as it was returned, URL-encoded")

// DecodeTimeCursor reads the timestamp~id cursor of messages.list and webhookEvents.list.
//
// The cursor is standard base64, whose "+" means a space in a query string, so a caller that puts
// it in a URL without encoding it sends a space. No cursor holds one, so a space is read as the
// "+" it was.
func DecodeTimeCursor(cursor string) (time.Time, string, error) {
	decoded, err := base64.StdEncoding.DecodeString(strings.ReplaceAll(cursor, " ", "+"))
	if err != nil {
		return time.Time{}, "", ErrInvalidCursor
	}
	// The first "~" ends the timestamp, which holds none; an id may hold one.
	stamp, id, found := strings.Cut(string(decoded), "~")
	if !found || id == "" {
		return time.Time{}, "", ErrInvalidCursor
	}
	at, err := time.Parse(time.RFC3339Nano, stamp)
	if err != nil {
		return time.Time{}, "", ErrInvalidCursor
	}
	return at, id, nil
}
