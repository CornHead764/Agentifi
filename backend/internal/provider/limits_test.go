package provider

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/emersion/go-imap/v2/imapclient"
	"github.com/stretchr/testify/require"

	"github.com/CornHead764/agentifi/backend/internal/domain"
)

func TestAMailServerOnThePrivateNetworkIsDialedOnlyWhenNamed(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer listener.Close()
	reached := make(chan struct{}, 8)
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			reached <- struct{}{}
			_ = conn.Close()
		}
	}()
	_, port, _ := net.SplitHostPort(listener.Addr().String())
	number, _ := strconv.Atoi(port)
	mailbox := &IMAPMailbox{Host: "localhost", Port: number, Username: "someone", Password: "invented",
		Dial: imapclient.DialInsecure}

	require.Equal(t, ErrMailHostPrivate, mailbox.Verify(t.Context()), "nothing about the address comes back")
	require.Empty(t, reached)

	mailbox.PrivateHosts = []string{" LocalHost "}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	require.NotErrorIs(t, mailbox.Verify(ctx), ErrMailHostPrivate)
	require.NotEmpty(t, reached)
}

func TestAnAddressWithAZoneIsNotPublic(t *testing.T) {
	for _, raw := range []string{"::1%lo", "fe80::1%eth0", "2606:4700:4700::1111%eth0"} {
		require.False(t, isPubliclyRoutable(netip.MustParseAddr(raw)), raw)
	}
}

func TestANumberNoFigureCouldBeIsNotWorkedOut(t *testing.T) {
	for _, raw := range []string{"1e2000000000", "-1e2000000000", "1e-2000000000", strings.Repeat("9", 5000)} {
		var n sfNumber
		require.NoError(t, json.Unmarshal([]byte(raw), &n))
		done := make(chan struct{})
		go func() {
			defer close(done)
			_, ok := n.rate()
			require.False(t, ok)
			_, ok = n.money()
			require.False(t, ok)
			require.Equal(t, domain.Date{}, n.date())
		}()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatalf("%.20s… was still being worked out", raw)
		}
	}
}

func TestABodyCutShortStillReads(t *testing.T) {
	body := strings.Repeat("Your statement is ready. ", imapBodyBytes/20)
	encoded := base64.StdEncoding.EncodeToString([]byte(body))
	var lines strings.Builder
	for len(encoded) > 76 {
		lines.WriteString(encoded[:76] + "\r\n")
		encoded = encoded[76:]
	}
	decoded := string(decodeIMAPPart("base64", []byte(lines.String()[:imapBodyBytes])))
	require.Greater(t, len(decoded), imapBodyBytes/2)
	require.True(t, strings.HasPrefix(body, decoded))
}

func TestAMessageWithTooMuchAttachedIsReadWithoutIt(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/token"):
			_, _ = w.Write([]byte(`{"access_token":"a","refresh_token":"r","token_type":"Bearer","expires_in":3600}`))
		case strings.HasSuffix(r.URL.Path, "/attachments"):
			_, _ = w.Write(bytes.Repeat([]byte(" "), MaxMailAttachmentBytes+2<<20))
		default:
			next := graphFixture("next", "-1h", false)
			next["body"] = map[string]any{"contentType": "text", "content": strings.Repeat("a", 20<<20)}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"value":            []any{graphFixture("big", "-2h", true), next},
				"@odata.deltaLink": "https://graph.example.invalid/delta",
			})
		}
	}))
	defer server.Close()
	mailbox := &GraphMailbox{ClientID: "app", Tenant: "tenant-1", Address: "bills@example.invalid",
		RefreshToken: "r", AuthBaseURL: server.URL, APIBaseURL: server.URL}
	messages, cursor, err := mailbox.ListNew(t.Context(), nil, 30*24*time.Hour)
	require.NoError(t, err)
	require.Len(t, messages, 2)
	require.Empty(t, messages[0].Attachments)
	require.Contains(t, string(cursor), "delta", "the mailbox moves on")
}
