package billers

import (
	"bytes"
	"fmt"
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
		{"credit", "Total balance: -$15.00", "paid", "80.00"},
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
	bill, note := FrontierClosedBill(older, next)
	require.Empty(t, note)
	require.Equal(t, "00012345678901234:2026-10-10", bill.ExternalID)
	require.Equal(t, "2026-11-02", bill.DueOn)
	require.Equal(t, "42.00", bill.AmountDue.String())
	require.Equal(t, string(domain.BillPaid), bill.Status)

	_, note = FrontierClosedBill(older, strings.Replace(next, "thank you - 42.00", "thank you - 20.00", 1))
	require.Contains(t, note, "could not be confirmed as paid")
	undated := strings.Replace(older, "Auto Pay is scheduled Nov 2", "", 1)
	_, note = FrontierClosedBill(undated, next)
	require.Contains(t, note, "no readable payment due date")
	bill, note = FrontierClosedBill(undated+"Due by  Return this section\n$\nNov 2", next)
	require.Empty(t, note)
	require.Equal(t, "2026-11-02", bill.DueOn)
}

func frontierPDF(lines []string) []byte {
	var content strings.Builder
	content.WriteString("BT\n/F1 12 Tf\n")
	for i, line := range lines {
		fmt.Fprintf(&content, "1 0 0 1 72 %d Tm\n(%s) Tj\n", 720-18*i, frontierPDFEscape(line))
	}
	content.WriteString("ET\n")

	objects := []string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] " +
			"/Resources << /Font << /F1 4 0 R >> >> /Contents 5 0 R >>",
		"<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>",
		fmt.Sprintf("<< /Length %d >>\nstream\n%sendstream", content.Len(), content.String()),
	}

	var out bytes.Buffer
	out.WriteString("%PDF-1.4\n")
	offsets := make([]int, len(objects))
	for i, body := range objects {
		offsets[i] = out.Len()
		fmt.Fprintf(&out, "%d 0 obj\n%s\nendobj\n", i+1, body)
	}

	// The xref entries are twenty bytes each, trailing space included; a reader
	// seeks by that width and reads the wrong object if one is short.
	startxref := out.Len()
	fmt.Fprintf(&out, "xref\n0 %d\n0000000000 65535 f \n", len(objects)+1)
	for _, at := range offsets {
		fmt.Fprintf(&out, "%010d 00000 n \n", at)
	}
	fmt.Fprintf(&out, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n",
		len(objects)+1, startxref)
	return out.Bytes()
}

func frontierPDFEscape(s string) string {
	return strings.NewReplacer(`\`, `\\`, "(", `\(`, ")", `\)`).Replace(s)
}

func TestFrontierReadsHistoryWhenDownloadIDsRestart(t *testing.T) {
	const account = "Account Number: Billing Date:"
	const newest = "000-123-4567-890123-4 Nov 10, 2026"
	const middle = "000-123-4567-890123-4 Oct 10, 2026"
	const oldest = "000-123-4567-890123-4 Sep 10, 2026"
	current := frontierPDF([]string{account, newest, "Total balance $60.00", "Due by Dec 2, 2026",
		"Previous balance 50.00", "Payment received by Nov 2, thank you - 50.00"})
	previous := frontierPDF([]string{account, middle, "Total balance $50.00", "Due by Nov 2, 2026",
		"Previous balance 40.00", "Payment received by Oct 2, thank you - 40.00"})
	earliest := frontierPDF([]string{account, oldest, "Total balance $40.00", "Due by Oct 2, 2026"})
	module := NewFrontier()
	page := &browser.StubPage{Location: module.LandingURL()}
	page.OnEvaluate = func(script string, arg any) (any, error) {
		if script != frontierStatementControls {
			return "Total balance $60.00\nDue date Dec 2, 2026", nil
		}
		if strings.HasSuffix(page.URL(), frontierHistoryPath) {
			return []string{"download-bill-1"}, nil
		}
		return []string{"download-bill-1", "download-bill-2"}, nil
	}
	page.OnClick = func(selector string) error {
		var data []byte
		switch selector {
		case frontierDownload:
			data = current
		case `button[data-testid="download-bill-2"]`:
			data = previous
		case `button[data-testid="download-bill-1"]`:
			require.True(t, strings.HasSuffix(page.URL(), frontierHistoryPath))
			data = earliest
		default:
			t.Fatalf("unexpected download selector %s", selector)
		}
		page.Download(browser.StubDownload{Payload: data})
		return nil
	}
	call := Call{Ctx: t.Context(), Page: page, Notes: &Notes{}, DiscoverSubaccounts: true}
	pull, err := module.FetchBills(call)
	require.NoError(t, err)
	require.Len(t, pull.Bills, 3)
	require.Len(t, pull.Subaccounts, 1)
	require.NotEmpty(t, pull.Subaccounts[0].MaskedNumber)
	require.NotContains(t, pull.Subaccounts[0].Label, pull.Subaccounts[0].ExternalID)
	for index, want := range []struct {
		date, status string
		pdf          []byte
	}{
		{"2026-11-10", "open", current}, {"2026-10-10", "paid", previous}, {"2026-09-10", "paid", earliest},
	} {
		got := pull.Bills[index]
		require.Equal(t, want.date, got.IssuedOn)
		require.Equal(t, want.status, got.Status)
		require.Equal(t, want.pdf, pull.Documents[got.ExternalID].Bytes)
	}

	doc, err := module.FetchDocument(call, pull.Bills[0])
	require.NoError(t, err)
	require.Equal(t, current, doc.Bytes)
	_, err = module.FetchDocument(call, pull.Bills[1])
	require.ErrorContains(t, err, "different statement")
}

func TestFrontierStartsTheNextPullOnTheBillingHome(t *testing.T) {
	module := NewFrontier()
	page := &browser.StubPage{Location: module.LandingURL() + frontierHistoryPath}
	require.NoError(t, module.openBilling(page))
	require.Equal(t, []string{module.LandingURL()}, page.Visited)
}
