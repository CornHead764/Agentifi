package browser

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/CornHead764/agentifi/backend/internal/testenv"
)

// A pull's time limit rests on this: closing a browser from another goroutine
// ends the page call in progress, which has no context of its own.
func TestClosingTheBrowserEndsAPageCallInProgress(t *testing.T) {
	testenv.Browser(t)
	release := make(chan struct{})
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/hangs" {
			<-release
			return
		}
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte("<!doctype html><title>Ready</title><body>ready</body>"))
	}))
	t.Cleanup(site.Close)
	t.Cleanup(func() { close(release) })
	engine := NewEngine(testSettings(t))
	t.Cleanup(func() { require.NoError(t, engine.Close()) })

	for name, call := range map[string]func(Page) error{
		"a navigation": func(page Page) error { return page.Goto(site.URL + "/hangs") },
		"a script": func(page Page) error {
			_, err := page.Evaluate(`() => new Promise(() => {})`, nil)
			return err
		},
		"a script that never yields": func(page Page) error {
			_, err := page.Evaluate(`() => { for (;;) {} }`, nil)
			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			context, err := engine.NewContext("", DefaultViewport)
			require.NoError(t, err)
			opened, err := OpenPage(context)
			require.NoError(t, err)
			page := Wrap(opened)
			require.NoError(t, page.Goto(site.URL))

			ended := make(chan error, 1)
			go func() { ended <- call(page) }()
			select {
			case err := <-ended:
				t.Fatalf("the call did not hang: %v", err)
			case <-time.After(500 * time.Millisecond):
			}
			closed := make(chan struct{})
			go func() { _ = context.Close(); close(closed) }()
			select {
			case err := <-ended:
				require.Error(t, err)
			case <-time.After(10 * time.Second):
				t.Fatal("the call outlived its browser")
			}
			select {
			case <-closed:
			case <-time.After(10 * time.Second):
				t.Fatal("the browser did not finish closing")
			}
		})
	}
}
