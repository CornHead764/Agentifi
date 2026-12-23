package service

import (
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/CornHead764/agentifi/backend/internal/domain"
	"github.com/CornHead764/agentifi/backend/internal/provider"
	"github.com/CornHead764/agentifi/backend/internal/store"
)

// Mail whose sender the mailbox's own mail service does not vouch for writes
// nothing until a person accepts it. docs/connectors/bills.md has the rule;
// provider/mailsender_test.go covers who is vouched for.

const dmarcFailed = "its mail service's check of the sender says dmarc=fail"

func doubted(message provider.MailMessage) provider.MailMessage {
	message.SenderDoubt = dmarcFailed
	return message
}

func TestAnUnverifiedBillWaitsForAPersonAndIsFiledOnceAccepted(t *testing.T) {
	received := time.Date(2026, time.September, 30, 7, 0, 0, 0, time.UTC)
	fixture := newMailFixture(t, []provider.MailMessage{doubted(alliantMail("<m1@mail.example.invalid>", received))})
	userID := member(t, fixture.space)
	fixture.mailbox.Alerts = NewAlerts(db(t))

	result, err := fixture.mailbox.Poll(t.Context(), fixture.space, fixture.connection.ID)
	require.NoError(t, err)
	require.Equal(t, 1, result.Held)
	require.Zero(t, result.Bills)
	connections, err := db(t).ListBillConnections(t.Context(), fixture.space)
	require.NoError(t, err)
	require.Empty(t, connections, "a held mail does not even make the provider's connection")

	rows, err := db(t).ListBillEmails(t.Context(), fixture.space, fixture.connection.ID, 10)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	held := rows[0]
	require.Equal(t, store.EmailOutcomeHeld, held.Outcome)
	require.Equal(t, domain.BillerAlliant, held.Biller)
	require.Equal(t, uuid.Nil, held.DocumentID)
	require.Equal(t, "A bill of 120.00 due 2026-10-26 on ••••5678. noreply@myaccount.alliantenergy.com "+
		"could not be verified: "+dmarcFailed+".", held.Note)
	cards := feedOf(t, fixture.space, userID, domain.AlertMailHeld)
	require.Len(t, cards, 1)
	require.Contains(t, cards[0].Body, "A bill of 120.00 due 2026-10-26")

	// Reading it again is not a person's word for it.
	again, err := fixture.mailbox.Reread(t.Context(), fixture.space, fixture.connection.ID, held.ID)
	require.NoError(t, err)
	require.Equal(t, store.EmailOutcomeHeld, again.Outcome)

	accepted, err := fixture.mailbox.Accept(t.Context(), fixture.space, fixture.connection.ID, held.ID)
	require.NoError(t, err)
	require.Equal(t, store.EmailOutcomeBill, accepted.Outcome)
	connections, err = db(t).ListBillConnections(t.Context(), fixture.space)
	require.NoError(t, err)
	require.Len(t, connections, 1)
	subaccounts, err := db(t).ListBillSubaccounts(t.Context(), fixture.space, connections[0].ID)
	require.NoError(t, err)
	require.Len(t, subaccounts, 1)
	bills, err := db(t).ListBills(t.Context(), fixture.space, subaccounts[0].ID)
	require.NoError(t, err)
	require.Len(t, bills, 1)
	require.Equal(t, accepted.BillID, bills[0].ID)
	require.Empty(t, feedOf(t, fixture.space, userID, domain.AlertMailHeld), "nothing is waiting any more")

	_, err = fixture.mailbox.Accept(t.Context(), fixture.space, fixture.connection.ID, held.ID)
	require.ErrorIs(t, err, ErrMailNotHeld)
}

func TestAnAcceptedMailFilesOnlyWhatThePersonWasShown(t *testing.T) {
	// The mail is fetched again by a message-id its sender chose, so another
	// under the same id can stand in its place.
	received := time.Date(2026, time.September, 30, 7, 0, 0, 0, time.UTC)
	fixture := newMailFixture(t, []provider.MailMessage{doubted(alliantMail("<m1@mail.example.invalid>", received))})
	_, err := fixture.mailbox.Poll(t.Context(), fixture.space, fixture.connection.ID)
	require.NoError(t, err)
	rows, err := db(t).ListBillEmails(t.Context(), fixture.space, fixture.connection.ID, 10)
	require.NoError(t, err)

	swapped := &fixture.reader.batches[0][0]
	swapped.HTML = strings.Replace(swapped.HTML, "120.00", "920.00", 1)
	accepted, err := fixture.mailbox.Accept(t.Context(), fixture.space, fixture.connection.ID, rows[0].ID)
	require.NoError(t, err)
	require.Equal(t, store.EmailOutcomeHeld, accepted.Outcome)
	require.Contains(t, accepted.Note, "920.00")

	accepted, err = fixture.mailbox.Accept(t.Context(), fixture.space, fixture.connection.ID, rows[0].ID)
	require.NoError(t, err)
	require.Equal(t, store.EmailOutcomeBill, accepted.Outcome, "shown the new figure, and accepted")
}

func TestAForwardIsHeldWhenItsForwarderIsNotVerified(t *testing.T) {
	// Anybody can type an address at the household's own domain.
	received := time.Date(2026, time.September, 30, 7, 0, 0, 0, time.UTC)
	fixture := newMailFixture(t, []provider.MailMessage{
		doubted(forwardedBillMail("<fw1@mail.example.invalid>", "alex@example.invalid", received)),
	})
	result, err := fixture.mailbox.Poll(t.Context(), fixture.space, fixture.connection.ID)
	require.NoError(t, err)
	require.Equal(t, 1, result.Held)
	rows, err := db(t).ListBillEmails(t.Context(), fixture.space, fixture.connection.ID, 10)
	require.NoError(t, err)
	require.Contains(t, rows[0].Note, "alex@example.invalid, who forwarded it, could not be verified")
}

func TestARulesMailFromAnUnverifiedSenderIsHeld(t *testing.T) {
	bill := doubted(utilityBill("<u1@mail.example.invalid>", "October 26, 2026", "120.00"))
	fixture := newMailRuleFixture(t, []provider.MailMessage{bill})
	rule := fixture.billRule(t)
	require.Equal(t, 1, fixture.poll(t).Held)
	require.Empty(t, fixture.filed(t))
	log := fixture.log(t)
	require.Equal(t, store.EmailOutcomeHeld, log[0].Outcome)
	require.Equal(t, rule.ID, log[0].RuleID)
	require.Contains(t, log[0].Note, `Rule "Utility bill": a bill of 120.00 due 2026-10-26`)

	accepted, err := fixture.mailbox.Accept(t.Context(), fixture.space, fixture.inbox.ID, log[0].ID)
	require.NoError(t, err)
	require.Equal(t, store.EmailOutcomeBill, accepted.Outcome)
	require.Len(t, fixture.filed(t), 1)
}

func TestMailThatWouldWriteNothingIsNotHeld(t *testing.T) {
	received := time.Date(2026, time.September, 30, 7, 0, 0, 0, time.UTC)
	fixture := newMailFixture(t, []provider.MailMessage{doubted(provider.MailMessage{
		ID: "<n1@mail.example.invalid>", Sender: "news@shop.example.invalid",
		Subject: "This week", ReceivedAt: received, Text: "Nothing is owed.",
	})})
	result, err := fixture.mailbox.Poll(t.Context(), fixture.space, fixture.connection.ID)
	require.NoError(t, err)
	require.Zero(t, result.Held)
	require.Equal(t, 1, result.Unrecognised)
}

func TestCheckingSendersSaysWhatWouldBeHeldAndWritesNothing(t *testing.T) {
	received := time.Date(2026, time.September, 30, 7, 0, 0, 0, time.UTC)
	fixture := newMailFixture(t, []provider.MailMessage{
		alliantMail("<m1@mail.example.invalid>", received),
		alliantMail("<m2@mail.example.invalid>", received.Add(time.Hour)),
		alliantMail("<m3@mail.example.invalid>", received.Add(2*time.Hour)),
	})
	_, err := fixture.mailbox.Poll(t.Context(), fixture.space, fixture.connection.ID)
	require.NoError(t, err)
	before, err := db(t).ListBillEmails(t.Context(), fixture.space, fixture.connection.ID, 10)
	require.NoError(t, err)
	fixture.reader.batches = [][]provider.MailMessage{{
		alliantMail("<m1@mail.example.invalid>", received),
		doubted(alliantMail("<m2@mail.example.invalid>", received.Add(time.Hour))),
	}}

	checks, err := fixture.mailbox.CheckSenders(t.Context(), *fixture.connection, 10)
	require.NoError(t, err)
	require.Len(t, checks, 3)
	require.True(t, checks[0].Gone)
	require.Equal(t, dmarcFailed, checks[1].Doubt)
	require.True(t, checks[2].Verified)
	after, err := db(t).ListBillEmails(t.Context(), fixture.space, fixture.connection.ID, 10)
	require.NoError(t, err)
	require.Equal(t, before, after)
}

func TestSharingAPublicMailDomainDoesNotMakeAForwarderTheHousehold(t *testing.T) {
	mailbox := &Mailbox{Forwarders: []string{"sam@gmail.com"}}
	for sender, want := range map[string]bool{
		"stranger@gmail.com": false, "bills@gmail.com": true, "sam@gmail.com": true, "": false,
	} {
		require.Equal(t, want, mailbox.forwardedByTheHousehold(sender, "bills@gmail.com"), sender)
	}
	require.True(t, mailbox.forwardedByTheHousehold("alex@home.example", "bills@home.example"))
}
