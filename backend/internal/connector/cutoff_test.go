package connector

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/CornHead764/agentifi/backend/internal/billers"
	"github.com/CornHead764/agentifi/backend/internal/browser"
	"github.com/CornHead764/agentifi/backend/internal/browser/agent"
	"github.com/CornHead764/agentifi/backend/internal/domain"
	"github.com/CornHead764/agentifi/backend/internal/merchants"
	"github.com/CornHead764/agentifi/backend/internal/provider"
)

// A page that never answers. The driver's calls take no context, so the one
// thing that ends them is the browser closing, which hangingBrowser plays: a
// call on it returns once Close has been called.

type hangingBrowser struct {
	closed chan struct{}
	page   *browser.StubPage
}

func newHangingBrowser() *hangingBrowser {
	return &hangingBrowser{
		closed: make(chan struct{}),
		page: &browser.StubPage{
			Location: "https://example.test/account",
			OnScreen: func() ([]byte, error) { return []byte("the page that hung"), nil },
		},
	}
}

func (h *hangingBrowser) open(agent.Open) (*OpenBrowser, error) {
	return &OpenBrowser{Page: h.page, Close: func() { close(h.closed) }}, nil
}

// await is a page call that outlasts any test unless the browser is closed.
func (h *hangingBrowser) await(t *testing.T) {
	t.Helper()
	select {
	case <-h.closed:
	case <-time.After(5 * time.Second):
		t.Error("the browser was never closed")
	}
}

func briefly(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	t.Cleanup(cancel)
	return ctx
}

func TestABillPullIsCutOffWhenItsTimeRunsOut(t *testing.T) {
	hung := newHangingBrowser()
	module := newFakeBrowser()
	module.fetchBills = func(billers.Call) (billers.Pull, error) {
		hung.await(t)
		// What a module makes of a browser that is gone is not the answer.
		return billers.Pull{NeedsSignIn: true, Reason: "the page went away"}, nil
	}
	engine := testEngine(t, module, hung.page)
	engine.Open = hung.open

	_, err := engine.Pull(briefly(t), provider.BillPullRequest{
		Provider: string(domain.BillerErie), Profile: "connection-1",
		SessionState: `{"cookies":[],"origins":[]}`,
		Credential:   map[string]string{"username": "alex", "password": "kept"},
	})
	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.Equal(t, []byte("the page that hung"), provider.ScreenshotOf(err))
	require.Equal(t, 1, module.fetched, "a closed browser is not a reason to sign in again")
	require.Zero(t, engine.Sessions())
}

func TestAKeepaliveIsCutOffWhenItsTimeRunsOut(t *testing.T) {
	hung := newHangingBrowser()
	hung.page.OnGoto = func(string) error { hung.await(t); return nil }
	engine := testEngine(t, newFakeBrowser(), hung.page)
	engine.Open = hung.open

	_, err := engine.Keepalive(briefly(t), string(domain.BillerErie), "connection-1", "",
		`{"cookies":[],"origins":[]}`)
	require.ErrorIs(t, err, context.DeadlineExceeded)
}

func TestAMerchantPullIsCutOffWhenItsTimeRunsOut(t *testing.T) {
	jar := json.RawMessage(`{"cookies":[],"origins":[]}`)
	for name, hang := range map[string]func(*fakeModule, *hangingBrowser){
		"reading the orders": func(module *fakeModule, hung *hangingBrowser) {
			module.fetch = func(merchants.Call) (merchants.Result, error) {
				hung.await(t)
				return merchants.Result{NeedsSignIn: true}, nil
			}
		},
		"signing in again": func(module *fakeModule, hung *hangingBrowser) {
			hung.page.OnGoto = func(string) error { hung.await(t); return nil }
			module.fetch = func(merchants.Call) (merchants.Result, error) {
				return merchants.Result{NeedsSignIn: true}, nil
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			hung := newHangingBrowser()
			module := &fakeModule{}
			hang(module, hung)
			opens := 0
			engine := Merchants{&Engine{
				Merchants: merchants.NewWith(module), Log: quietLog(),
				Open: func(open agent.Open) (*OpenBrowser, error) {
					opens++
					if name == "signing in again" && opens == 1 {
						return &OpenBrowser{Page: &browser.StubPage{}}, nil
					}
					return hung.open(open)
				},
			}}
			_, err := engine.Fetch(briefly(t), module.ID(), jar, 30, nil, nil, nil, keptMerchantLogin())
			require.ErrorIs(t, err, context.DeadlineExceeded)
		})
	}
}

func TestABrowserThatOpensTooLateIsClosed(t *testing.T) {
	hung := newHangingBrowser()
	module := newFakeBrowser()
	engine := testEngine(t, module, hung.page)
	ctx, cancel := context.WithCancel(t.Context())
	engine.Open = func(open agent.Open) (*OpenBrowser, error) {
		cancel()
		return hung.open(open)
	}
	_, err := engine.Pull(ctx, provider.BillPullRequest{
		Provider: string(domain.BillerErie), Profile: "connection-1",
		SessionState: `{"cookies":[],"origins":[]}`,
	})
	require.ErrorIs(t, err, context.Canceled)
	hung.await(t)
	require.Zero(t, module.fetched)
}
