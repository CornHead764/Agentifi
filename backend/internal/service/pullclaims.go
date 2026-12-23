package service

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/CornHead764/agentifi/backend/internal/provider"
)

// pullClaims is which connections have a pull running in this process.
// Process-wide because a service is built per request. Two pulls of one
// connection would be two browsers on one profile, which the engine refuses.
//
// A claim is held by the pull and by its call into the engine, which can
// outlast it (see answered), and is free once both have let go.
type pullClaims struct {
	mu      sync.Mutex
	holders map[uuid.UUID]int
}

var (
	billPulls     pullClaims
	merchantPulls pullClaims
)

func (c *pullClaims) claim(id uuid.UUID) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.holders[id] > 0 {
		return false
	}
	c.hold(id)
	return true
}

// join holds id beside whoever holds it already.
func (c *pullClaims) join(id uuid.UUID) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.hold(id)
}

func (c *pullClaims) hold(id uuid.UUID) {
	if c.holders == nil {
		c.holders = map[uuid.UUID]int{}
	}
	c.holders[id]++
}

func (c *pullClaims) release(id uuid.UUID) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.holders[id]--; c.holders[id] <= 0 {
		delete(c.holders, id)
	}
}

func (c *pullClaims) held(id uuid.UUID) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.holders[id] > 0
}

// ErrPullRunning is a pull asked for while one of the same connection is
// already running here.
var ErrPullRunning = errors.New("a pull of this is already running; it will say how it went when it finishes")

func BillPullRunning(id uuid.UUID) bool { return billPulls.held(id) }

// MerchantPullRunning is a pull of the account running here; an invoice
// backfill holds the same claim but is not a pull.
func MerchantPullRunning(id uuid.UUID) bool {
	if _, backfilling := MerchantBackfillRunning(id); backfilling {
		return false
	}
	return merchantPulls.held(id)
}

// PullProgress is what a running merchant pull is doing: the line its module
// last reported, when the pull began and when the line last changed.
type PullProgress struct {
	Line      string
	StartedAt time.Time
	UpdatedAt time.Time
}

// merchantPullProgress is the progress of each account's running pull in this
// process, beside the claim it holds.
var merchantPullProgress sync.Map

// MerchantPullProgress is the progress of the account's running pull, if one
// has begun reporting.
func MerchantPullProgress(id uuid.UUID) (PullProgress, bool) {
	found, ok := merchantPullProgress.Load(id)
	if !ok {
		return PullProgress{}, false
	}
	return found.(PullProgress), true
}

// trackMerchantPull has the pull's engine and module report into
// MerchantPullProgress; the returned func ends the tracking.
func trackMerchantPull(ctx context.Context, id uuid.UUID) (context.Context, func()) {
	started := time.Now()
	hear := func(line string) {
		if ctx.Err() != nil {
			// The engine of a pull that was given up on, still winding down.
			return
		}
		merchantPullProgress.Store(id, PullProgress{Line: line, StartedAt: started, UpdatedAt: time.Now()})
	}
	hear("Starting the update")
	return provider.WithPullProgress(ctx, hear), func() { merchantPullProgress.Delete(id) }
}

// pullTimeout bounds a pull nobody is waiting on: the background pull a
// sign-in starts, and an Update now whose page went away. Without it a
// provider that never answers would hold the claim for the process's life.
const pullTimeout = 10 * time.Minute

// engineGrace is how long past the end of a call's context the engine has to
// photograph the page and close the browser before nothing waits for it.
const engineGrace = 30 * time.Second

// answered makes one call into the engine for id and stops waiting for it a
// grace after ctx ends, whatever the engine is doing. A call left behind holds
// id's claim until it returns, so no second browser opens on its profile.
func answered[T any](
	ctx context.Context, claims *pullClaims, id uuid.UUID, grace time.Duration, call func() (T, error),
) (T, error) {
	type answer struct {
		value T
		err   error
	}
	if grace <= 0 {
		grace = engineGrace
	}
	done := make(chan answer, 1)
	claims.join(id)
	go func() {
		var got answer
		defer func() {
			if raised := recover(); raised != nil {
				got.err = fmt.Errorf("the connector stopped on a fault: %v", raised)
			}
			claims.release(id)
			done <- got
		}()
		got.value, got.err = call()
	}()
	select {
	case got := <-done:
		return got.value, got.err
	case <-ctx.Done():
	}
	late := time.NewTimer(grace)
	defer late.Stop()
	select {
	case got := <-done:
		return got.value, got.err
	case <-late.C:
		var none T
		return none, ctx.Err()
	}
}

// recordTimeout bounds writing how a pull ended, which runs detached from the
// pull's own bound: that bound running out can be why the pull ended.
const recordTimeout = 30 * time.Second

func recordingContext(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), recordTimeout)
}

// inBackground runs a pull whose claim the caller holds, on its own context,
// since the starting request will have answered long before.
func (c *pullClaims) inBackground(id uuid.UUID, run func(ctx context.Context)) {
	c.inBackgroundFor(id, pullTimeout, run)
}

// inBackgroundFor is inBackground with its own bound.
func (c *pullClaims) inBackgroundFor(id uuid.UUID, timeout time.Duration, run func(ctx context.Context)) {
	go func() {
		defer c.release(id)
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()
		run(ctx)
	}()
}
