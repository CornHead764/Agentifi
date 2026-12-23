package provider

import (
	"bufio"
	"bytes"
	"io"
	"net/http"
	"regexp"
	"strings"

	"github.com/CornHead764/agentifi/backend/internal/httpx"
)

// Whether a mail is from who it says. A From address is typed by the sender,
// and so is every header the mail left its sender with, an
// Authentication-Results among them. Each server a mail passes puts its own
// headers above those already there, so what the mailbox's own mail service
// found is told from what the sender wrote by where it stands.
// docs/connectors/bills.md has the rule.

// MailHeader is one header field, unfolded.
type MailHeader struct {
	Name  string
	Value string
}

// mailHeadBytes is as much of a message's header as is read. What the
// mailbox's own service added is at the top.
const mailHeadBytes = 256 << 10

// parseMailHeaders is a message's header fields in the order they stand, the
// last added first, up to the blank line that ends them.
func parseMailHeaders(raw []byte) []MailHeader {
	var out []MailHeader
	for _, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimSuffix(line, "\r")
		if line == "" {
			break
		}
		if line[0] == ' ' || line[0] == '\t' {
			if len(out) > 0 {
				out[len(out)-1].Value += " " + strings.TrimSpace(line)
			}
			continue
		}
		name, value, ok := strings.Cut(line, ":")
		if !ok {
			// Not a field, so not one of a server's own: nothing below is read.
			break
		}
		out = append(out, MailHeader{Name: strings.TrimSpace(name), Value: strings.TrimSpace(value)})
	}
	return out
}

// microsoftFrontDoor is in the name of every server that takes mail into
// Exchange Online from outside, whoever sent it and from whichever tenant.
const microsoftFrontDoor = ".mail.protection.outlook.com"

var receivedByMicrosoft = regexp.MustCompile(`(?i)\bby\s+[a-z0-9-]+(?:\.[a-z0-9-]+)*\.outlook\.com\b`)

const (
	senderUnchecked = "its mail service left no check of the sender"
	senderDetoured  = "it was handed on by a server that is not the mail service's own"
)

// microsoftSender reads what Exchange Online made of a mail's sender, and says
// why not when it does not vouch for them.
//
// Exchange writes Authentication-Results with no server name in it, so a
// sender can write one that looks the same. It writes it above the Received
// line of its front door, though, where no sender can put anything. A mail
// sent inside the mailbox's own tenant passes no front door and is not
// checked; X-MS-Exchange-Organization-AuthAs says so of one, and Exchange
// strips that header from mail arriving from anywhere else.
func microsoftSender(headers []MailHeader, sender, mailbox string) (verified bool, doubt string) {
	domain := mailDomain(sender)
	var results, authenticated []string
	received, arrived := 0, false
	for _, one := range headers {
		switch strings.ToLower(one.Name) {
		case "received":
			received++
			if arrived {
				continue
			}
			if strings.Contains(strings.ToLower(one.Value), microsoftFrontDoor) {
				arrived = true
			} else if !receivedByMicrosoft.MatchString(one.Value) {
				return false, senderDetoured
			}
		case "authentication-results":
			if !arrived {
				results = append(results, one.Value)
			}
		case "x-ms-exchange-organization-authas":
			authenticated = append(authenticated, one.Value)
		}
	}
	if !arrived {
		if received > 0 && domain != "" && domain == mailDomain(mailbox) &&
			len(authenticated) == 1 && strings.EqualFold(authenticated[0], "Internal") {
			return true, ""
		}
		return false, senderUnchecked
	}
	doubt = senderUnchecked
	for _, one := range results {
		pass, said := dmarcPass(one, domain)
		if pass {
			return true, ""
		}
		if said != "" {
			doubt = said
		}
	}
	return false, doubt
}

// namedServerSender reads what the server calling itself name made of a
// mail's sender. A server that puts its name on its results removes any that
// arrive already bearing it (RFC 8601, section 5) and adds its own above the
// rest, so only the topmost is read, and only under that name.
func namedServerSender(headers []MailHeader, sender, name string) (verified bool, doubt string) {
	if name == "" {
		return false, "no mail server is named that may vouch for this mailbox's senders"
	}
	for _, one := range headers {
		if !strings.EqualFold(one.Name, "Authentication-Results") {
			continue
		}
		plain, _ := withoutComments(one.Value)
		said, _, _ := strings.Cut(plain, ";")
		id := strings.Fields(said)
		if len(id) == 0 || !strings.EqualFold(id[0], name) {
			return false, senderUnchecked
		}
		pass, doubt := dmarcPass(one.Value, mailDomain(sender))
		if !pass && doubt == "" {
			doubt = senderUnchecked
		}
		return pass, doubt
	}
	return false, senderUnchecked
}

// dmarcPass says whether one server's results hold a DMARC pass for domain,
// and what they hold instead. DMARC is the check that ties the domain shown in
// From to one that SPF or DKIM proved. Results naming it more than once, in a
// comment or a quote as much as anywhere, are not a pass: a part of them
// repeats what the sender sent.
func dmarcPass(results, domain string) (pass bool, doubt string) {
	plain, ok := withoutComments(results)
	if !ok || domain == "" || strings.Count(strings.ToLower(results), "dmarc") != 1 {
		return false, ""
	}
	result, from := "", ""
	for _, part := range strings.Split(plain, ";") {
		fields := strings.Fields(strings.ToLower(part))
		if len(fields) == 0 || !strings.HasPrefix(fields[0], "dmarc=") {
			continue
		}
		result = strings.TrimPrefix(fields[0], "dmarc=")
		for _, property := range fields[1:] {
			if named, found := strings.CutPrefix(property, "header.from="); found {
				from = named
			}
		}
	}
	switch {
	case result == "":
		return false, ""
	case result != "pass":
		return false, "its mail service's check of the sender says dmarc=" + plainWord(result)
	case from != domain:
		return false, "its mail service checked another domain than the sender's"
	}
	return true, ""
}

var notAWord = regexp.MustCompile(`[^a-z]+`)

// plainWord is a DMARC result fit for a sentence.
func plainWord(result string) string {
	if word := notAWord.ReplaceAllString(result, ""); word != "" && len(word) <= 20 {
		return word
	}
	return "unknown"
}

// withoutComments drops a header value's (comments) and "quoted strings",
// where a sender's own text may stand. False when either is left open.
func withoutComments(value string) (string, bool) {
	var out strings.Builder
	depth, quoted, escaped := 0, false, false
	for _, r := range value {
		switch {
		case escaped:
			escaped = false
		case r == '\\' && (quoted || depth > 0):
			escaped = true
		case r == '"' && depth == 0:
			quoted = !quoted
		case quoted:
		case r == '(':
			depth++
		case r == ')' && depth > 0:
			depth--
			out.WriteByte(' ')
		case depth == 0:
			out.WriteRune(r)
		}
	}
	return out.String(), depth == 0 && !quoted
}

func mailDomain(address string) string {
	at := strings.LastIndex(address, "@")
	if at < 0 {
		return ""
	}
	return strings.ToLower(strings.TrimSpace(address[at+1:]))
}

// readMailHead sends req and reads the answer, a message, as far as the end of
// its header.
func readMailHead(doer httpx.Doer, req *http.Request) (httpx.Response, error) {
	response, err := doer.Do(req)
	if err != nil {
		return httpx.Response{}, err
	}
	defer response.Body.Close()
	out := httpx.Response{Status: response.StatusCode, Header: response.Header}
	reader := bufio.NewReader(io.LimitReader(response.Body, mailHeadBytes))
	for {
		line, err := reader.ReadBytes('\n')
		out.Body = append(out.Body, line...)
		if err == io.EOF || (err == nil && out.OK() && len(bytes.TrimRight(line, "\r\n")) == 0) {
			return out, nil
		}
		if err != nil {
			return out, err
		}
	}
}
