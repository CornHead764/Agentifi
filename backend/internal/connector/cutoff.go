package connector

import (
	"context"

	"github.com/CornHead764/agentifi/backend/internal/browser"
	"github.com/CornHead764/agentifi/backend/internal/browser/agent"
)

// cutOff holds a browser to ctx. The driver's calls take no context, so a page
// that never answers holds its caller until the browser is closed: when ctx
// ends first, the page's picture is taken and shut closes what the pull drives.
//
// The returned func is called once, when the pull's own work has returned. It
// answers nil when the pull beat ctx, and otherwise ctx's error with the page
// as it stood, which replaces whatever the module made of a closed browser.
func (e *Engine) cutOff(ctx context.Context, name string, page func() browser.Page, shut func()) func() error {
	var failure error
	closed := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		defer close(closed)
		failure = ctx.Err()
		_ = e.guard(name, "giving up", func() error {
			failure = agent.Pictured(page(), failure)
			return nil
		})
		_ = e.guard(name, "giving up", func() error {
			shut()
			return nil
		})
	})
	return func() error {
		if stop() {
			return nil
		}
		<-closed
		return failure
	}
}

// heldTo is cutOff over the session's browser and its HTTP caller, both of
// which the session has by now or opens through attach.
func (e *Engine) heldTo(ctx context.Context, s *session) func() error {
	return e.cutOff(ctx, s.name, s.page, func() {
		s.release()
		if s.closeFetcher != nil {
			s.closeFetcher()
		}
	})
}

// attach gives the session a browser that was just opened, and answers ctx's
// error when it ended meanwhile: cutOff has then been and gone, and closing
// the session is what closes this browser.
func (s *session) attach(ctx context.Context, opened *OpenBrowser) error {
	s.Attach(opened)
	return ctx.Err()
}

// page is the page the session drives now, nil without a browser.
func (s *session) page() browser.Page {
	if opened := s.Opened(); opened != nil {
		return opened.Page
	}
	return nil
}
