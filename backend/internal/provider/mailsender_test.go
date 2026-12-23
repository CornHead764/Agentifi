package provider

import (
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapclient"
	"github.com/emersion/go-imap/v2/imapserver"
	"github.com/emersion/go-imap/v2/imapserver/imapmemserver"
	"github.com/stretchr/testify/require"
)

// The header lines are in the shape Exchange Online and Gmail write them, with
// invented hosts, addresses and ids. The rule under test is the one in
// docs/connectors/bills.md: only what the mailbox's own mail service added
// counts, and a sender can write any line below it.

const (
	exchangeInside = "Received: from AB1PR01MB0001.prod.example-01.prod.outlook.com (::1) by\r\n" +
		" CD1PR01MB0002.prod.example-01.prod.outlook.com with HTTPS; Mon, 5 Oct 2026 12:00:03 +0000\r\n"
	exchangeFrontDoor = "Received: from mail.sender.example (192.0.2.10) by\r\n" +
		" EF1EXAMPLE00000001.mail.protection.outlook.com (10.0.0.1) with Microsoft SMTP Server\r\n" +
		" (version=TLS1_3) id 15.20.1.1; Mon, 5 Oct 2026 12:00:01 +0000\r\n"
	exchangePass = "Authentication-Results: spf=pass (sender IP is 192.0.2.10)\r\n" +
		" smtp.mailfrom=bounce.utility.example; dkim=pass (signature was verified)\r\n" +
		" header.d=utility.example;dmarc=pass action=none\r\n" +
		" header.from=utility.example;compauth=pass reason=100\r\n"
	exchangeFail = "Authentication-Results: spf=fail (sender IP is 192.0.2.66)\r\n" +
		" smtp.mailfrom=evil.example; dkim=none (message not signed)\r\n" +
		" header.d=none;dmarc=fail action=quarantine\r\n" +
		" header.from=utility.example;compauth=fail reason=000\r\n"
	asInternal = "X-MS-Exchange-Organization-AuthAs: Internal\r\n"
	rest       = "From: Utility <billing@utility.example>\r\nSubject: Your bill\r\n\r\nbody\r\n"
)

func TestExchangeVouchesOnlyThroughWhatItAddedItself(t *testing.T) {
	for name, tc := range map[string]struct {
		head     string
		sender   string
		verified bool
		doubt    string
	}{
		"a pass above the front door": {
			head: exchangeInside + exchangePass + exchangeFrontDoor, verified: true,
		},
		"a redirect inside the tenant keeps the first check": {
			head: exchangeInside + exchangeInside + exchangePass + exchangeFrontDoor, verified: true,
		},
		"a fail": {
			head: exchangeInside + exchangeFail + exchangeFrontDoor, doubt: "dmarc=fail",
		},
		"a sender's own pass under Exchange's fail": {
			head: exchangeInside + exchangeFail + exchangeFrontDoor + exchangePass, doubt: "dmarc=fail",
		},
		"a sender's own pass where Exchange left nothing": {
			head: exchangeInside + exchangeFrontDoor + exchangePass, doubt: senderUnchecked,
		},
		"a sender's own pass above a front door of their own": {
			head:  exchangeInside + exchangeFrontDoor + exchangePass + exchangeFrontDoor,
			doubt: senderUnchecked,
		},
		"a pass for another domain": {
			head: exchangeInside + exchangePass + exchangeFrontDoor, sender: "billing@other.example",
			doubt: "another domain",
		},
		"a pass for the parent of the sender's domain": {
			head: exchangeInside + exchangePass + exchangeFrontDoor, sender: "billing@mail.utility.example",
			doubt: "another domain",
		},
		"no DMARC record": {
			head: exchangeInside + strings.Replace(exchangePass, "dmarc=pass", "dmarc=bestguesspass", 1) +
				exchangeFrontDoor, doubt: "dmarc=bestguesspass",
		},
		"a pass inside the sender's own words": {
			head: exchangeInside + "Authentication-Results: spf=none smtp.mailfrom=\"x; dmarc=pass" +
				" header.from=utility.example\"; dkim=none (dmarc=pass header.from=utility.example)" +
				" header.d=none\r\n" + exchangeFrontDoor, doubt: senderUnchecked,
		},
		"two DMARC results in one line": {
			head: exchangeInside + "Authentication-Results: dmarc=pass header.from=utility.example;" +
				"dmarc=fail header.from=utility.example\r\n" + exchangeFrontDoor, doubt: senderUnchecked,
		},
		"a comment left to swallow the real result": {
			head: exchangeInside + "Authentication-Results: spf=fail smtp.mailfrom=x;dmarc=pass" +
				" header.from=utility.example;(;dmarc=fail header.from=utility.example;)\r\n" +
				exchangeFrontDoor, doubt: senderUnchecked,
		},
		"an open quote": {
			head: exchangeInside + "Authentication-Results: spf=none smtp.mailfrom=\"x;" +
				"dmarc=pass header.from=utility.example\r\n" + exchangeFrontDoor, doubt: senderUnchecked,
		},
		"handed on by another server": {
			head: "Received: from gateway.example (192.0.2.7) by gateway.example with SMTP; x\r\n" +
				exchangePass + exchangeFrontDoor, doubt: senderDetoured,
		},
		"no trace of a journey": {head: exchangePass, doubt: senderUnchecked},
		"no headers":            {head: "", doubt: senderUnchecked},
	} {
		t.Run(name, func(t *testing.T) {
			sender := tc.sender
			if sender == "" {
				sender = "billing@utility.example"
			}
			verified, doubt := microsoftSender(parseMailHeaders([]byte(tc.head+rest)), sender, "bills@home.example")
			require.Equal(t, tc.verified, verified, doubt)
			if tc.verified {
				require.Empty(t, doubt)
				return
			}
			require.Contains(t, doubt, tc.doubt)
		})
	}
}

func TestMailFromInsideTheTenantIsVouchedForOnlyFromInside(t *testing.T) {
	const alex = "alex@home.example"
	check := func(head, sender string) bool {
		verified, _ := microsoftSender(parseMailHeaders([]byte(head+rest)), sender, "bills@home.example")
		return verified
	}
	require.True(t, check(exchangeInside+asInternal, alex))
	require.False(t, check(exchangeInside, alex), "nothing says who sent it")
	require.False(t, check(asInternal, alex), "nothing says it went through Exchange")
	require.False(t, check(exchangeInside+asInternal, "billing@utility.example"),
		"a person in the tenant is not the utility")
	require.False(t, check(exchangeInside+"X-MS-Exchange-Organization-AuthAs: Anonymous\r\n", alex))
	require.False(t, check(exchangeInside+"X-MS-Exchange-Organization-AuthAs: Anonymous\r\n"+asInternal, alex))
	require.False(t, check(exchangeInside+exchangeFrontDoor+asInternal, alex),
		"it came in from outside, whatever it says of itself")
}

func TestANamedServerVouchesOnlyInTheTopmostResults(t *testing.T) {
	const (
		pass = "Authentication-Results: mx.google.com; dkim=pass header.i=@utility.example header.s=s1;\r\n" +
			" spf=pass (google.com: domain of b@utility.example) smtp.mailfrom=b@utility.example;\r\n" +
			" dmarc=pass (p=REJECT sp=REJECT dis=NONE) header.from=utility.example\r\n"
		fail  = "Authentication-Results: mx.google.com; dmarc=fail (p=NONE) header.from=utility.example\r\n"
		other = "Authentication-Results: mx.evil.example; dmarc=pass header.from=utility.example\r\n"
	)
	check := func(head, server string) (bool, string) {
		return namedServerSender(parseMailHeaders([]byte(head+rest)), "billing@utility.example", server)
	}
	verified, _ := check(pass+other, "mx.google.com")
	require.True(t, verified)
	for _, head := range []string{fail + pass, other + pass, other, "", "Authentication-Results: ;\r\n" + pass} {
		verified, doubt := check(head, "mx.google.com")
		require.False(t, verified, head)
		require.NotEmpty(t, doubt)
	}
	verified, doubt := check(pass, "")
	require.False(t, verified)
	require.Contains(t, doubt, "no mail server is named")
}

func TestMailAuthServerIsTheOneNamedForTheHost(t *testing.T) {
	named := []string{"imap.example.org = mx.example.org", "nonsense"}
	require.Equal(t, "mx.example.org", MailAuthServer("IMAP.example.org", named))
	require.Equal(t, "mx.google.com", MailAuthServer("imap.gmail.com", named))
	require.Empty(t, MailAuthServer("imap.elsewhere.example", named))
}

func TestGraphMailIsCheckedByTheMessageAsReceived(t *testing.T) {
	for name, tc := range map[string]struct {
		status   int
		raw      string
		verified bool
		doubt    string
		stops    bool
	}{
		"a pass":     {status: http.StatusOK, raw: exchangeInside + exchangePass + exchangeFrontDoor + rest, verified: true},
		"a fail":     {status: http.StatusOK, raw: exchangeInside + exchangeFail + exchangeFrontDoor + rest, doubt: "dmarc=fail"},
		"unreadable": {status: http.StatusNotFound, raw: "{}", doubt: "could not be read"},
		// Read again on the next poll rather than held for good.
		"a server in trouble": {status: http.StatusServiceUnavailable, raw: "{}", stops: true},
	} {
		t.Run(name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if strings.HasSuffix(r.URL.Path, "/token") {
					w.Header().Set("Content-Type", "application/json")
					_, _ = w.Write([]byte(`{"access_token":"a","token_type":"Bearer","expires_in":3600}`))
					return
				}
				require.Equal(t, "/users/bills@home.example/messages/graph-1/$value", r.URL.Path)
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.raw + strings.Repeat("attached\r\n", 1000)))
			}))
			defer server.Close()
			mailbox := &GraphMailbox{ClientID: "app", Tenant: "tenant-1", Address: "bills@home.example",
				RefreshToken: "r", AuthBaseURL: server.URL, APIBaseURL: server.URL}
			message := MailMessage{Sender: "billing@utility.example"}
			err := mailbox.checkSender(t.Context(), "graph-1", &message)
			require.Equal(t, tc.stops, err != nil)
			require.Equal(t, tc.verified, message.SenderVerified)
			require.Contains(t, message.SenderDoubt, tc.doubt)
		})
	}
}

func TestIMAPMailIsCheckedByItsHeader(t *testing.T) {
	const from = "From: Utility <billing@utility.example>\r\nTo: bills@home.example\r\n" +
		"Subject: Your bill\r\nMessage-ID: <%@utility.example>\r\nDate: Mon, 5 Oct 2026 12:00:00 +0000\r\n" +
		"Content-Type: text/plain\r\n\r\nAmount due: $42.00\r\n"
	user := imapmemserver.NewUser("bills", "invented")
	require.NoError(t, user.Create("INBOX", nil))
	for id, head := range map[string]string{
		"real":   "Authentication-Results: mx.home.example; dmarc=pass header.from=utility.example\r\n",
		"forged": "Authentication-Results: mx.evil.example; dmarc=pass header.from=utility.example\r\n",
	} {
		raw := head + strings.Replace(from, "%", id, 1)
		_, err := user.Append("INBOX", literal{strings.NewReader(raw), int64(len(raw))}, &imap.AppendOptions{})
		require.NoError(t, err)
	}
	store := imapmemserver.New()
	store.AddUser(user)
	server := imapserver.New(&imapserver.Options{
		NewSession: func(*imapserver.Conn) (imapserver.Session, *imapserver.GreetingData, error) {
			return store.NewSession(), nil, nil
		},
		InsecureAuth: true,
	})
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	go func() { _ = server.Serve(listener) }()
	defer server.Close()
	_, port, _ := net.SplitHostPort(listener.Addr().String())
	number, _ := strconv.Atoi(port)

	mailbox := &IMAPMailbox{Host: "localhost", Port: number, Username: "bills", Password: "invented",
		Dial: imapclient.DialInsecure, PrivateHosts: []string{"localhost"}, AuthServer: "mx.home.example"}
	messages, _, err := mailbox.ListNew(t.Context(), nil, 24*365*10*time.Hour)
	require.NoError(t, err)
	require.Len(t, messages, 2)
	for _, message := range messages {
		require.Equal(t, "billing@utility.example", message.Sender)
		require.Contains(t, message.Text, "Amount due", "the body still reads beside the header")
		require.Equal(t, strings.Contains(message.ID, "real@"), message.SenderVerified, message.ID)
	}
	fetched, found, err := mailbox.Fetch(t.Context(), "<real@utility.example>")
	require.NoError(t, err)
	require.True(t, found)
	require.True(t, fetched.SenderVerified)
}

type literal struct {
	*strings.Reader
	size int64
}

func (l literal) Size() int64 { return l.size }
