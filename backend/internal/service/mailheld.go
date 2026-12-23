package service

import (
	"context"
	"fmt"
	"strings"

	"github.com/CornHead764/agentifi/backend/internal/billmail"
	"github.com/CornHead764/agentifi/backend/internal/domain"
	"github.com/CornHead764/agentifi/backend/internal/provider"
	"github.com/CornHead764/agentifi/backend/internal/store"
	"github.com/CornHead764/agentifi/backend/internal/textutil"
)

// A From address is whatever the sender typed, so a mail files a bill or posts
// a transaction on its own only when the mailbox's mail service vouches for
// the sender (provider.MailMessage.SenderVerified). Anything else that would
// is held until a person accepts it.

// reading is how one message is being read.
type reading struct {
	// replace overwrites the row of a message already logged.
	replace bool
	// accepted is the note of the held message a person accepted.
	accepted string
}

// hold logs a message as waiting for a person instead of letting it write what
// it would, and reports whether it did. For mail the household forwarded, the
// sender in question is whoever forwarded it: the quoted one is their word.
func (m *Mailbox) hold(
	ctx context.Context, spaceID store.SpaceID, connection store.EmailConnection,
	message provider.MailMessage, read billmail.Message, would string, row store.BillEmail,
	out *MailPollResult, how reading,
) bool {
	if message.SenderVerified {
		return false
	}
	who := message.Sender
	if read.Sender != strings.ToLower(message.Sender) {
		who += ", who forwarded it,"
	}
	doubt := textutil.FirstNonBlank(message.SenderDoubt, "nothing checked the sender")
	row.Note = fmt.Sprintf("%s. %s could not be verified: %s.", would, who, doubt)
	if how.accepted != "" && how.accepted == row.Note {
		return false
	}
	row.Outcome = store.EmailOutcomeHeld
	m.record(ctx, spaceID, connection, read, row, how.replace)
	out.Held++
	if !how.replace {
		m.tellHeld(ctx, spaceID, read, would)
	}
	return true
}

func (m *Mailbox) tellHeld(
	ctx context.Context, spaceID store.SpaceID, read billmail.Message, would string,
) {
	if m.Alerts == nil {
		return
	}
	if _, err := m.Alerts.DeliverToSpace(ctx, spaceID, domain.AlertHit{
		Type:  domain.AlertMailHeld,
		Title: "An emailed bill is waiting for you",
		Body: fmt.Sprintf("%s, from %s. The sender could not be verified, so nothing was filed. "+
			"Accept it under Recent mail if it is real.", would, read.Sender),
		URL: "/settings/email", DedupeKey: heldCondition(read.ID), Ongoing: true,
	}); err != nil {
		m.log().Error("mailbox: delivering a held-mail alert", "error", err)
	}
}

func heldCondition(messageID string) string { return "mail-held:" + messageID }

// claimedBills is what a parser's claim would file, in words.
func claimedBills(claim billmail.Claim) string {
	if len(claim.Bills) == 0 || claim.Proposed {
		return "A bill whose figures could not be read"
	}
	said := make([]string, 0, len(claim.Bills))
	for _, bill := range claim.Bills {
		said = append(said, billSaid(bill))
	}
	return "A bill of " + strings.Join(said, ", and one of ")
}

func billSaid(bill billmail.Bill) string {
	said := fmt.Sprintf("%s due %s", bill.AmountDue, bill.DueOn)
	if account := textutil.FirstNonBlank(bill.MaskedNumber, bill.ExternalID); account != "" {
		said += " on " + account
	}
	return said
}

// ruleWould is what a rule that claims the message would do, in words.
func ruleWould(rule store.MailRule, message billmail.Message) string {
	named := fmt.Sprintf("Rule %q: ", rule.Name)
	if rule.Action == store.MailRuleBill {
		bill, err := rule.Rule().ExtractBill(message)
		if err != nil {
			return named + "a bill it could not read"
		}
		return named + "a bill of " + billSaid(bill)
	}
	read, err := rule.Rule().Extract(message)
	if err != nil {
		return named + "a transaction it could not read"
	}
	posting := rulePostings(rule, read, message.ReceivedAt)[0]
	return named + fmt.Sprintf("%s on %s as %s", posting.Amount, posting.Date, posting.Payee)
}
