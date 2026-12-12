package logger

import (
	"context"
	"errors"
)

// Failure logs msg as an error, unless the request was cancelled by its caller: somebody who
// closes a page while it loads is no fault of the server, and is logged as information.
//
// The context is asked, not the error: PostgreSQL answers a cancelled statement with "canceling
// statement due to user request" for a deadline that ran out too, and that one stays an error, as
// does every fault of a request that is still wanted.
func Failure(ctx context.Context, l Logger, msg string) {
	if errors.Is(ctx.Err(), context.Canceled) {
		l.WithField("cancelled", true).Info(msg)
		return
	}
	l.Error(msg)
}
