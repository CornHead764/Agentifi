package service

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/CornHead764/agentifi/backend/internal/domain"
	"github.com/CornHead764/agentifi/backend/internal/provider"
	"github.com/CornHead764/agentifi/backend/internal/store"
)

// An engine that does not come back when its context ends: the bound is still
// the bound for whoever waits, and the claim stays with the engine.

// stuckBillsAgent ignores its context: a call on one connection's profile
// returns only once let go. A pass reaches every space's connections, so the
// rest answer.
type stuckBillsAgent struct {
	fakeBillsAgent
	profile string
	letGo   chan struct{}
}

func (a *stuckBillsAgent) hang(profile string) {
	if profile == a.profile {
		<-a.letGo
	}
}

func (a *stuckBillsAgent) Pull(ctx context.Context, request provider.BillPullRequest) (provider.BillPull, error) {
	a.hang(request.Profile)
	return a.fakeBillsAgent.Pull(context.WithoutCancel(ctx), request)
}

func (a *stuckBillsAgent) Keepalive(
	ctx context.Context, providerID, profile, site, session string,
) (provider.BillKeepalive, error) {
	a.hang(profile)
	return provider.BillKeepalive{OK: true, SignedIn: true}, nil
}

func newStuckBillsAgent(t *testing.T, fixture bridgeFixture) (*stuckBillsAgent, func()) {
	t.Helper()
	connection, err := fixture.bills.store.GetBillConnection(t.Context(), fixture.space, fixture.connection.ID)
	require.NoError(t, err)
	agent := &stuckBillsAgent{
		profile:        billProfileID(connection),
		fakeBillsAgent: fakeBillsAgent{answers: []map[string]any{okPull(`{"token":"rolled-two"}`)}},
		letGo:          make(chan struct{}),
	}
	released := false
	release := func() {
		if !released {
			released = true
			close(agent.letGo)
		}
	}
	t.Cleanup(release)
	return agent, release
}

func TestAStuckBillEngineIsLeftBehindAtTheBound(t *testing.T) {
	fixture := newBridgeFixture(t, domain.BillerAlliant)
	agent, release := newStuckBillsAgent(t, fixture)
	fixture.bills.Agent = agent
	fixture.bills.PullTimeout = 200 * time.Millisecond
	fixture.bills.PullGrace = 10 * time.Millisecond

	result, err := fixture.bills.Pull(t.Context(), fixture.space, fixture.connection.ID)
	require.NoError(t, err)
	require.Equal(t, store.BillPullFailed, result.Status)
	ran, err := fixture.bills.store.GetBillConnection(t.Context(), fixture.space, fixture.connection.ID)
	require.NoError(t, err)
	require.Contains(t, ran.LastPullError, "did not answer within")

	// Its browser may still be open on the profile.
	require.True(t, BillPullRunning(fixture.connection.ID))
	_, err = fixture.bills.Pull(t.Context(), fixture.space, fixture.connection.ID)
	require.ErrorIs(t, err, ErrPullRunning)

	release()
	awaitPullClaim(t, &billPulls, fixture.connection.ID)
	fixture.bills.PullTimeout = 0
	result, err = fixture.bills.Pull(t.Context(), fixture.space, fixture.connection.ID)
	require.NoError(t, err)
	require.Equal(t, store.BillPullOK, result.Status)
}

func TestAStuckKeepaliveEndsAndIsNotRetriedEveryTick(t *testing.T) {
	// Erie's profile is touched when it has been left alone (domain.Billers).
	fixture := newBridgeFixture(t, domain.BillerErie)
	agent, _ := newStuckBillsAgent(t, fixture)
	fixture.bills.Agent = agent
	fixture.bills.PullTimeout = 50 * time.Millisecond
	fixture.bills.PullGrace = 10 * time.Millisecond
	now := time.Now().UTC().AddDate(0, 0, 60)

	fixture.bills.KeepaliveDue(t.Context(), now)
	touched, err := fixture.bills.store.GetBillConnection(t.Context(), fixture.space, fixture.connection.ID)
	require.NoError(t, err)
	require.WithinDuration(t, now, lastTouch(touched), time.Second)
}

// stuckMerchantAgent's fetch ignores its context until let go.
type stuckMerchantAgent struct {
	*fakeMerchantAgent
	letGo chan struct{}
}

func (a *stuckMerchantAgent) Fetch(
	context.Context, domain.MerchantID, json.RawMessage, int, []string, []string, []string,
	*provider.MerchantCredential,
) (provider.MerchantFetchResult, error) {
	<-a.letGo
	return provider.MerchantFetchResult{}, nil
}

func TestAStuckMerchantEngineIsLeftBehindAtTheBound(t *testing.T) {
	agent := &fakeMerchantAgent{signIn: provider.MerchantSignInSignedIn}
	merchants, st, space, account := merchantsWithAgent(t, agent)
	state, err := merchants.StartSignIn(t.Context(), space, account.ID, "alex@example.com", "kept", "", "")
	require.NoError(t, err)
	require.NoError(t, merchants.CompleteSignIn(t.Context(), space, account.ID, state.SessionID, ""))
	stuck := &stuckMerchantAgent{fakeMerchantAgent: agent, letGo: make(chan struct{})}
	merchants.Agent = stuck
	merchants.PullGrace = 10 * time.Millisecond
	ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()

	_, err = merchants.pull(ctx, space, account.ID, 30, false)
	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.Contains(t, accountNow(t, st, space, account).LastSyncError, "did not answer in time")
	require.True(t, MerchantPullRunning(account.ID))
	close(stuck.letGo)
	awaitPullClaim(t, &merchantPulls, account.ID)
}

func TestTheBanksAreSyncedBeforeAnythingThatDrivesABrowser(t *testing.T) {
	fixture := newBridgeFixture(t, domain.BillerAlliant)
	pulls := func() int {
		fixture.agent.mu.Lock()
		defer fixture.agent.mu.Unlock()
		return len(fixture.agent.factors)
	}
	asked, before := 0, -1
	scheduler := &Scheduler{
		Store: fixture.bills.store, Bills: fixture.bills, Sync: &Sync{},
		BanksOn: func() bool {
			asked++
			before = pulls()
			return false
		},
		Now: fixture.bills.now, Log: quietLogger(),
	}
	scheduler.RunDue(t.Context())
	require.Equal(t, 1, asked)
	require.Zero(t, before, "a bill was pulled before the banks had their turn")
	require.Positive(t, pulls(), "the due bill was still pulled")
}
