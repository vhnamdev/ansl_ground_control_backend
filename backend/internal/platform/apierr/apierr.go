// Package apierr builds Connect errors with consistent codes so the frontend
// can rely on them (see docs/API.md §Errors).
package apierr

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"connectrpc.com/connect"
)

// InvalidArgument: the request is malformed.
func InvalidArgument(format string, args ...any) error {
	return connect.NewError(connect.CodeInvalidArgument, fmt.Errorf(format, args...))
}

// NotFound: the resource does not exist or is not visible to the caller.
func NotFound(format string, args ...any) error {
	return connect.NewError(connect.CodeNotFound, fmt.Errorf(format, args...))
}

// PermissionDenied: authenticated but not allowed.
func PermissionDenied(format string, args ...any) error {
	return connect.NewError(connect.CodePermissionDenied, fmt.Errorf(format, args...))
}

// FailedPrecondition: system state forbids the action (lease held, robot
// offline, mission invalid...). Clients should not retry blindly.
func FailedPrecondition(format string, args ...any) error {
	return connect.NewError(connect.CodeFailedPrecondition, fmt.Errorf(format, args...))
}

// AlreadyExists: create conflicts with an existing resource.
func AlreadyExists(format string, args ...any) error {
	return connect.NewError(connect.CodeAlreadyExists, fmt.Errorf(format, args...))
}

// Aborted: optimistic concurrency conflict; client should reload and retry.
func Aborted(format string, args ...any) error {
	return connect.NewError(connect.CodeAborted, fmt.Errorf(format, args...))
}

// Unavailable: a dependency (robot link, NATS) is down; retry may succeed.
func Unavailable(format string, args ...any) error {
	return connect.NewError(connect.CodeUnavailable, fmt.Errorf(format, args...))
}

// Internal logs the real cause and returns an opaque error to the client.
func Internal(ctx context.Context, log *slog.Logger, op string, err error) error {
	if errors.Is(err, context.Canceled) {
		return connect.NewError(connect.CodeCanceled, err)
	}
	log.ErrorContext(ctx, "internal error", "op", op, "err", err)
	return connect.NewError(connect.CodeInternal, errors.New("internal error"))
}
