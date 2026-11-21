// Package fleetview is a read-only, eventually consistent cache of the fleet
// registry for services other than fleet. The fleet service is the single
// writer of the NATS KV bucket "fleet_registry"; every other service watches
// it instead of calling fleet synchronously on the hot path (ADR-002).
package fleetview

import (
	"context"
	"errors"
	"log/slog"
	"sync"

	"github.com/nats-io/nats.go/jetstream"
	"google.golang.org/protobuf/proto"

	apiv1 "github.com/ansl/ground-control/backend/gen/orgcs/api/v1"
	"github.com/ansl/ground-control/backend/internal/platform/auth"
)

// Reader is what services depend on (makes handlers testable with a fake).
type Reader interface {
	Get(robotID string) (*apiv1.Robot, bool)
	List() []*apiv1.Robot
}

// View is a KV-backed Reader.
type View struct {
	log   *slog.Logger
	mu    sync.RWMutex
	items map[string]*apiv1.Robot
	ready chan struct{}
}

// Watch starts watching the bucket and returns once the initial snapshot has
// been loaded (or ctx is done).
func Watch(ctx context.Context, log *slog.Logger, kv jetstream.KeyValue) (*View, error) {
	v := &View{log: log, items: map[string]*apiv1.Robot{}, ready: make(chan struct{})}
	w, err := kv.WatchAll(ctx)
	if err != nil {
		return nil, err
	}
	go v.run(ctx, w)
	select {
	case <-v.ready:
		return v, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (v *View) run(ctx context.Context, w jetstream.KeyWatcher) {
	defer func() { _ = w.Stop() }()
	readyClosed := false
	for {
		select {
		case <-ctx.Done():
			return
		case e, ok := <-w.Updates():
			if !ok {
				return
			}
			if e == nil { // end of initial snapshot
				if !readyClosed {
					close(v.ready)
					readyClosed = true
				}
				continue
			}
			v.apply(e)
		}
	}
}

func (v *View) apply(e jetstream.KeyValueEntry) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if e.Operation() != jetstream.KeyValuePut {
		delete(v.items, e.Key())
		return
	}
	r := &apiv1.Robot{}
	if err := proto.Unmarshal(e.Value(), r); err != nil {
		v.log.Error("fleetview: bad registry entry", "key", e.Key(), "err", err)
		return
	}
	v.items[e.Key()] = r
}

// Get returns a copy-safe pointer (treat as read-only).
func (v *View) Get(robotID string) (*apiv1.Robot, bool) {
	v.mu.RLock()
	defer v.mu.RUnlock()
	r, ok := v.items[robotID]
	return r, ok
}

// List returns all robots (read-only pointers).
func (v *View) List() []*apiv1.Robot {
	v.mu.RLock()
	defer v.mu.RUnlock()
	out := make([]*apiv1.Robot, 0, len(v.items))
	for _, r := range v.items {
		out = append(out, r)
	}
	return out
}

// ErrNotFound is returned when the robot does not exist or is not visible to
// the caller. The two cases are deliberately indistinguishable so that robot
// existence does not leak across tenants.
var ErrNotFound = errors.New("robot not found")

// Authorize returns the robot if p has at least the needed level. A robot
// that is missing or invisible yields ErrNotFound (indistinguishable); a
// visible robot the caller may not drive yields ErrNotAllowed.
func Authorize(r Reader, p *auth.Principal, robotID string, need Level) (*apiv1.Robot, error) {
	robot, ok := r.Get(robotID)
	if !ok {
		return nil, ErrNotFound
	}
	got := Access(p, robot)
	switch {
	case got == LevelNone:
		return nil, ErrNotFound
	case got < need:
		return nil, ErrNotAllowed
	}
	return robot, nil
}

// Static is an in-memory Reader for tests.
type Static map[string]*apiv1.Robot

// Get implements Reader.
func (s Static) Get(id string) (*apiv1.Robot, bool) { r, ok := s[id]; return r, ok }

// List implements Reader.
func (s Static) List() []*apiv1.Robot {
	out := make([]*apiv1.Robot, 0, len(s))
	for _, r := range s {
		out = append(out, r)
	}
	return out
}
