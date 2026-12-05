package billers

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"golang.org/x/text/encoding/charmap"

	"github.com/CornHead764/agentifi/backend/internal/browser"
	"github.com/CornHead764/agentifi/backend/internal/domain"
)

func TestFrontierReadsTheEncodedStatementHeader(t *testing.T) {
	const statement = "Account Number:   Billing Date:\n000-123-4567-890123-4   Nov 10, 2026"
	var encoded strings.Builder
	for _, r := range statement {
		if r == '\n' {
			encoded.WriteRune(r)
			continue
		}
		b, ok := charmap.CodePage037.EncodeRune(r)
		require.True(t, ok)
		encoded.WriteRune(rune(b))
	}
	got := readFrontierStatement(decodeFrontierStatement(encoded.String()))
	require.Equal(t, "00012345678901234:2026-11-10", got.key())
}

func TestFrontierCurrentBill(t *testing.T) {
	const statement = "Statement summary Account Number: 000-123-4567-890123-4 Bill Date: Nov 10, 2026\nPayment Due Date: December 2, 2026 Total Amount Due: 80.00"
	for _, test := range []struct {
		name, page, status, amount string
	}{
		{"open", "Total balance\n$45.00\nDue date\nDecember 2, 2026", "open", "45.00"},
		{"amount due without currency and date only on the statement", "Amount due 45.00", "open", "45.00"},
		{"paid", "Total balance: $0.00", "paid", "80.00"},
		{"missing balance", "Due date: December 2, 2026", "open", "80.00"},
		{"different due date", "Total balance: $45.00\nDue date: January 2, 2027", "", ""},
		{"conflicting balances use the statement", "Total balance: $45.00\nTotal balance: $50.00\nDue date: December 2, 2026", "open", "80.00"},
	} {
		t.Run(test.name, func(t *testing.T) {
			bill, note := FrontierCurrentBill(test.page, statement, domain.NewDate(2026, time.November, 15))
			ok := note == ""
			require.Equal(t, test.status != "", ok)
			if !ok {
				return
			}
			require.Equal(t, "00012345678901234:2026-11-10", bill.ExternalID)
			require.Equal(t, "2026-12-02", bill.DueOn)
			require.Equal(t, test.status, bill.Status)
			require.Equal(t, test.amount, bill.AmountDue.String())
		})
	}
}

func TestFrontierDownloadsFromMyBilling(t *testing.T) {
	page := &browser.StubPage{}
	module := NewFrontier()
	require.NoError(t, module.openBilling(page))
	require.Equal(t, []string{"https://frontier.com/pages/account/billing"}, page.Visited)
	require.NoError(t, module.openBilling(page))
	require.Len(t, page.Visited, 1)

	for _, body := range []string{"%PDF-1.4 invented", "<html>Sign in</html>"} {
		ready := false
		page.OnWaitFor = func(script string, timeout time.Duration) error {
			require.Equal(t, frontierDownloadReady, script)
			require.Equal(t, 25*time.Second, timeout)
			ready = true
			return nil
		}
		page.OnClick = func(selector string) error {
			require.True(t, ready)
			require.Equal(t, frontierDownload, selector)
			page.Download(browser.StubDownload{Payload: []byte(body)})
			return nil
		}
		file, err := frontierDownloadStatement(t.Context(), page)
		if body[0] == '<' {
			require.Error(t, err)
		} else {
			require.NoError(t, err)
			require.Equal(t, body, string(file))
		}
	}
}

func TestFrontierUsesTheUpcomingStatementDuringABalanceOutage(t *testing.T) {
	const statement = "Account Number: Billing Date:\n000-123-4567-890123-4 Dec 20, 2026\n" +
		"Total balance\n$\n42.00\nAuto Pay is scheduled\n$\nPrevious balance 99.00   Jan 5\nTotal balance 42.00"
	bill, note := FrontierCurrentBill("", statement, domain.NewDate(2026, time.December, 24))
	require.Empty(t, note)
	require.Equal(t, "42.00", bill.AmountDue.String())
	require.Equal(t, "2027-01-05", bill.DueOn)
	require.Equal(t, bill.DueOn, bill.AutopayOn)

	_, note = FrontierCurrentBill("", statement, domain.NewDate(2027, time.January, 6))
	require.Contains(t, note, "payment date has passed")
}

func TestFrontierImportsAnOlderStatementWhenTheNextShowsPayment(t *testing.T) {
	const older = "Account Number: Billing Date:\n000-123-4567-890123-4 Oct 10, 2026\n" +
		"Total balance $42.00\nAuto Pay is scheduled Nov 2"
	const next = "Account Number: Billing Date:\n000-123-4567-890123-4 Nov 10, 2026\n" +
		"Previous balance 42.00\nPayment received by Nov 2, thank you - 42.00"
	bill, ok := FrontierClosedBill(older, next)
	require.True(t, ok)
	require.Equal(t, "00012345678901234:2026-10-10", bill.ExternalID)
	require.Equal(t, "2026-11-02", bill.DueOn)
	require.Equal(t, "42.00", bill.AmountDue.String())
	require.Equal(t, string(domain.BillPaid), bill.Status)

	_, ok = FrontierClosedBill(older, strings.Replace(next, "thank you - 42.00", "thank you - 20.00", 1))
	require.False(t, ok, "a partial payment does not settle the statement")
}
