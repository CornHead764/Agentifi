package billers

import (
	"cmp"
	"context"
	"errors"
	"net/url"
	"regexp"
	"strings"
	"time"

	"golang.org/x/text/encoding/charmap"

	"github.com/CornHead764/agentifi/backend/internal/billmail"
	"github.com/CornHead764/agentifi/backend/internal/browser"
	"github.com/CornHead764/agentifi/backend/internal/domain"
)

const (
	frontierBillingPath   = "/pages/account/billing"
	frontierHistoryPath   = "/billing-history/statements"
	frontierDownload      = `button[data-agentifi-frontier-download]`
	frontierDownloadReady = `() => {
		const buttons = Array.from(document.querySelectorAll('button')).filter(button =>
			!button.disabled && button.getClientRects().length > 0)
		const current = buttons.find(button => button.dataset.testid === 'download-bill-1')
		const matches = buttons.filter(button =>
			/^Download Bill$/i.test((button.getAttribute('aria-label') || button.innerText).trim()))
		const target = current || (matches.length === 1 ? matches[0] : null)
		document.querySelectorAll('[data-agentifi-frontier-download]').forEach(button =>
			button.removeAttribute('data-agentifi-frontier-download'))
		if (!target) return false
		target.setAttribute('data-agentifi-frontier-download', '')
		return true
	}`
	frontierStatementControls = `() => Array.from(document.querySelectorAll('button[data-testid^="download-bill-"]'))
		.filter(button => !button.disabled && button.getClientRects().length > 0)
		.map(button => button.dataset.testid)`
	frontierStatementLimit = 3
)

type Frontier struct {
	Draft
}

func NewFrontier() *Frontier {
	biller, _ := domain.BillerByID(domain.BillerFrontier)
	home, _ := url.Parse(biller.Home)
	billingURL := home.ResolveReference(&url.URL{Path: frontierBillingPath}).String()
	return &Frontier{Draft: Draft{
		BillerID: biller.ID, Home: biller.Home, SignIn: biller.Home,
		Landing: billingURL, AccountArea: frontierInside, AccountPage: billingURL,
	}}
}

func frontierInside(address string) bool {
	u, err := url.Parse(address)
	if err != nil || u.Scheme != "https" || (u.Host != "frontier.com" && u.Host != "www.frontier.com") {
		return false
	}
	return u.Path == frontierBillingPath || strings.HasPrefix(u.Path, frontierBillingPath+"/")
}

func frontierDownloadStatement(ctx context.Context, page browser.Page) ([]byte, error) {
	return newFrontierDownloader(page).current(ctx)
}

type frontierDownloader struct {
	page      browser.Page
	downloads chan browser.Download
}

func newFrontierDownloader(page browser.Page) frontierDownloader {
	downloads := make(chan browser.Download, 1)
	page.OnDownload(func(download browser.Download) {
		select {
		case downloads <- download:
		default:
		}
	})
	return frontierDownloader{page: page, downloads: downloads}
}

func (d frontierDownloader) current(ctx context.Context) ([]byte, error) {
	if err := d.waitCurrent(); err != nil {
		return nil, err
	}
	return d.from(ctx, frontierDownload)
}

func (d frontierDownloader) waitCurrent() error {
	if err := d.page.WaitForFunction(frontierDownloadReady, 25*time.Second); err != nil {
		return errors.Join(errors.New("Frontier did not show a current Download Bill button"), err)
	}
	return nil
}

func (d frontierDownloader) from(ctx context.Context, selector string) ([]byte, error) {
	if err := d.page.Click(selector); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	select {
	case download := <-d.downloads:
		body, err := download.Bytes()
		if err != nil {
			return nil, err
		}
		if !isPDF(body) {
			return nil, errors.New("Frontier did not return a PDF statement")
		}
		return body, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

var (
	frontierAccountNumber = regexp.MustCompile(`(?i)\baccount\s*(?:number|no\.?|#)\s*:?\s*` + frontierAccount)
	frontierIssuedLabel   = regexp.MustCompile(`(?i)\b(?:bill(?:ing)?|statement)\s+date\s*:?\s*` + frontierDate)
	frontierHeaderRow     = regexp.MustCompile(`(?i)\baccount\s+number\s*:\s*billing\s+date\s*:\s*` + frontierAccount + `\s+` + frontierDate)
	frontierDueLabel      = regexp.MustCompile(`(?i)\b(?:payment\s+)?due(?:\s+(?:date|by|on))?\s*:?\s*` + frontierDate)
	frontierBalanceLabel  = regexp.MustCompile(`(?i)\btotal\s+balance\s*:?\s*` + frontierMoney)
	frontierAmountLabel   = regexp.MustCompile(`(?i)\b(?:total\s+)?amount\s+due\s*:?\s*` + frontierMoney)
	frontierAccountSep    = regexp.MustCompile(`[^0-9]`)
	frontierScheduled     = regexp.MustCompile(`(?im)\bauto\s*pay\s+(?:is\s+)?scheduled(?:\s+on)?[ \t]*([^\n]*(?:\n[^\n]*){0,2})`)
	frontierRemittanceDue = regexp.MustCompile(`(?im)^[ \t]*due by\b[^\n]*\n[ \t]*\$[ \t]*\n[ \t]*([^\n]+)`)
	frontierMonthDay      = regexp.MustCompile(`(?i)\b(jan[a-z]*|feb[a-z]*|mar[a-z]*|apr[a-z]*|may|jun[a-z]*|jul[a-z]*|aug[a-z]*|sep[a-z]*|oct[a-z]*|nov[a-z]*|dec[a-z]*)\s+([0-9]{1,2})\b`)
	frontierPrevious      = regexp.MustCompile(`(?i)\bprevious\s+balance\s*:?\s*` + frontierMoney)
	frontierPayment       = regexp.MustCompile(`(?im)^\s*payment(?:s)? received[^\n]*?(?:,|thank you)\s*(?:thank you\s*)?` + frontierMoney)
	frontierDownloadID    = regexp.MustCompile(`^download-bill-[0-9]+$`)
)

const (
	frontierAccount = `((?:[0-9][ \t\p{Pd}\x{2212}]*){16}[0-9])\b`
	frontierDate    = `((?:[a-z]{3,9}\.?\s+[0-9]{1,2},?\s+[0-9]{4}|[0-9]{1,2}[/-][0-9]{1,2}[/-][0-9]{4}|[0-9]{4}-[0-9]{2}-[0-9]{2})\b)`
	frontierMoney   = `(-?\s*\$?\s*[0-9][0-9,]*\.[0-9]{2})\b`
)

type frontierStatement struct {
	account string
	issued  string
}

func readFrontierStatement(statement string) frontierStatement {
	if header := frontierHeaderRow.FindStringSubmatch(statement); header != nil {
		return frontierStatement{account: frontierAccountSep.ReplaceAllString(header[1], ""), issued: DayIn(header[2])}
	}
	return frontierStatement{
		account: frontierAccountSep.ReplaceAllString(frontierField(frontierAccountNumber, statement), ""),
		issued:  DayIn(frontierField(frontierIssuedLabel, statement)),
	}
}

// Frontier's IBM-encoded statement font has no Unicode map. PDFText presents
// its bytes as Latin-1 code points. The header identifies a successful decode.
func frontierStatementText(pdf []byte) string {
	return decodeFrontierStatement(billmail.PDFText(pdf))
}

func decodeFrontierStatement(text string) string {
	if readFrontierStatement(text).key() != "" {
		return text
	}
	decoded := strings.Map(func(r rune) rune {
		if r == ' ' || r == '\n' || r > 255 {
			return r
		}
		return charmap.CodePage037.DecodeByte(byte(r))
	}, text)
	if frontierHeaderRow.MatchString(decoded) {
		return decoded
	}
	return text
}

func frontierField(pattern *regexp.Regexp, text string) string {
	values := pattern.FindAllStringSubmatch(text, -1)
	var field string
	for _, value := range values {
		next := strings.TrimSpace(value[1])
		if field != "" && field != next {
			return ""
		}
		field = next
	}
	return field
}

func frontierAmount(text string, labels ...*regexp.Regexp) (domain.Money, bool) {
	for _, label := range labels {
		var amount domain.Money
		found := false
		for _, match := range label.FindAllStringSubmatch(text, -1) {
			value, ok := Amount(match[1])
			if !ok || (found && value.Cmp(amount) != 0) {
				return domain.Zero, false
			}
			amount, found = value, true
		}
		if found {
			return amount, true
		}
	}
	return domain.Zero, false
}

func (s frontierStatement) key() string {
	if s.account == "" || s.issued == "" {
		return ""
	}
	return s.account + ":" + s.issued
}

func frontierAutopay(text, issued string) string {
	return frontierCycleDay(frontierField(frontierScheduled, text), issued)
}

func frontierStatementDue(text, issued string) string {
	return cmp.Or(DayIn(frontierField(frontierDueLabel, text)),
		frontierCycleDay(frontierField(frontierRemittanceDue, text), issued))
}

// The payment slip prints the month and day. Its billing date anchors the
// year, including a December cycle due in January.
func frontierCycleDay(text, issued string) string {
	parts := frontierMonthDay.FindAllStringSubmatch(text, -1)
	if len(parts) != 1 {
		return ""
	}
	date, err := time.Parse(time.DateOnly, issued)
	if err != nil {
		return ""
	}
	for _, year := range []time.Time{date, date.AddDate(1, 0, 0)} {
		stated, err := time.Parse("Jan 2 2006", parts[0][1][:3]+" "+parts[0][2]+" "+year.Format("2006"))
		if err == nil && !stated.Before(date) && !stated.After(date.AddDate(0, 0, 60)) {
			return stated.Format(time.DateOnly)
		}
	}
	return ""
}

// FrontierCurrentBill prefers the live balance. An upcoming statement can
// supply its billed amount while the portal's live balance is unavailable.
func FrontierCurrentBill(billing, statement string, today domain.Date) (Bill, string) {
	s := readFrontierStatement(statement)
	if s.account == "" {
		return Bill{}, "Frontier's statement did not show a readable account number"
	}
	if s.issued == "" {
		return Bill{}, "Frontier's statement did not show a readable bill date"
	}
	amount, ok := frontierAmount(billing, frontierBalanceLabel, frontierAmountLabel)
	autopay := cmp.Or(frontierAutopay(billing, s.issued), frontierAutopay(statement, s.issued))
	statementDue := frontierStatementDue(statement, s.issued)
	pageDue := DayIn(frontierField(frontierDueLabel, billing))
	if pageDue != "" && statementDue != "" && pageDue != statementDue {
		return Bill{}, "Frontier's billing page and statement show different due dates"
	}
	// For this bill layout, Frontier says Auto Pay pays the total balance on the due date.
	due := cmp.Or(pageDue, statementDue, autopay)
	if due == "" {
		return Bill{}, "Frontier did not show a readable payment due date"
	}
	status := domain.BillOpen
	if !ok {
		if due < today.String() {
			return Bill{}, "Frontier's live balance was unavailable and the statement's payment date has passed"
		}
		amount, ok = frontierAmount(statement, frontierAmountLabel, frontierBalanceLabel)
		if !ok {
			return Bill{}, "Frontier did not show a readable amount due"
		}
	} else if !Owes(amount) {
		amount, ok = frontierAmount(statement, frontierAmountLabel, frontierBalanceLabel)
		if !ok {
			return Bill{}, "Frontier's paid statement did not show a readable original amount due"
		}
		status = domain.BillPaid
	}
	return Bill{
		Subaccount: s.account, ExternalID: s.key(), IssuedOn: s.issued, DueOn: due,
		AmountDue: amount, Currency: "USD", Status: string(status), AutopayOn: autopay,
	}, ""
}

func (m *Frontier) openBilling(page browser.Page) error {
	isBillingHome := func() bool {
		address := page.URL()
		if !frontierInside(address) {
			return false
		}
		u, _ := url.Parse(address)
		return strings.TrimSuffix(u.Path, "/") == frontierBillingPath
	}
	if isBillingHome() {
		return nil
	}
	if err := page.Goto(m.LandingURL()); err != nil {
		return err
	}
	page.Settle()
	if !isBillingHome() {
		return ErrNeedsSignIn
	}
	return nil
}

func (m *Frontier) Subaccounts(call Call) ([]Subaccount, error) {
	if call.Page == nil {
		return nil, nil
	}
	if err := m.openBilling(call.Page); err != nil {
		return nil, err
	}
	pdf, err := frontierDownloadStatement(call.Ctx, call.Page)
	if err != nil {
		return nil, err
	}
	s := readFrontierStatement(frontierStatementText(pdf))
	if s.account == "" {
		call.Notes.Addf("Frontier's statement did not show a readable account number")
		return nil, nil
	}
	return []Subaccount{frontierSubaccount(s.account)}, nil
}

func (m *Frontier) FetchBills(call Call) (Pull, error) {
	if call.Page == nil {
		return m.NoPage(), nil
	}
	if err := m.openBilling(call.Page); errors.Is(err, ErrNeedsSignIn) {
		return m.SignInAgain(nil), nil
	} else if err != nil {
		return Pull{}, err
	}
	downloads := newFrontierDownloader(call.Page)
	if err := downloads.waitCurrent(); err != nil {
		if err := call.Page.Goto(m.LandingURL()); err != nil {
			return Pull{}, err
		}
		call.Page.Settle()
		if !frontierInside(call.Page.URL()) {
			return m.SignInAgain(nil), nil
		}
		if err := downloads.waitCurrent(); err != nil {
			return Pull{}, err
		}
	}
	pdf, err := downloads.from(call.Ctx, frontierDownload)
	if err != nil {
		return Pull{}, err
	}
	var billing string
	if err := browser.EvaluateInto(call.Page, `() => document.body.innerText`, nil, &billing); err != nil {
		return Pull{}, err
	}
	latest := frontierStatementText(pdf)
	bill, note := FrontierCurrentBill(billing, latest, domain.DateOf(call.At()))
	if note != "" {
		call.Notes.Addf("%s", note)
		return Pull{}, nil
	}
	if !call.DiscoverSubaccounts && !call.Wanted(bill.Subaccount) {
		call.Notes.Addf("Frontier's statement is for an account that was not selected")
		return Pull{}, nil
	}
	out := Pull{
		Bills: []Bill{bill}, Subaccounts: []Subaccount{frontierSubaccount(bill.Subaccount)},
		Documents: map[string]*Document{bill.ExternalID: frontierDocument(bill, pdf)},
	}
	newer := latest
	previousIssue := bill.IssuedOn
	readControls := func() []string {
		var controls []string
		if err := browser.EvaluateInto(call.Page, frontierStatementControls, nil, &controls); err != nil {
			call.Notes.Addf("Frontier's older statement controls could not be read")
		}
		return controls
	}
	seenStatements := map[string]bool{bill.ExternalID: true}
	readOlder := func(controls []string, skipCurrent bool) bool {
		for _, id := range controls[:min(len(controls), frontierStatementLimit)] {
			if len(out.Bills) >= frontierStatementLimit || !frontierInside(call.Page.URL()) {
				return false
			}
			if !frontierDownloadID.MatchString(id) || (skipCurrent && id == "download-bill-1") {
				continue
			}
			file, err := downloads.from(call.Ctx, `button[data-testid="`+id+`"]`)
			if err != nil {
				call.Notes.Addf("A Frontier historical statement could not be downloaded")
				// A late download could be mistaken for the next click.
				return false
			}
			statement := frontierStatementText(file)
			identity := readFrontierStatement(statement)
			if identity.account != bill.Subaccount || identity.issued >= previousIssue || seenStatements[identity.key()] {
				continue
			}
			older, note := FrontierClosedBill(statement, newer)
			newer, previousIssue = statement, identity.issued
			if note != "" {
				call.Notes.Addf("%s", note)
				continue
			}
			seenStatements[older.ExternalID] = true
			out.Bills = append(out.Bills, older)
			out.Documents[older.ExternalID] = frontierDocument(older, file)
		}
		return true
	}
	if readOlder(readControls(), true) && len(out.Bills) < frontierStatementLimit {
		if err := call.Page.Goto(m.LandingURL() + frontierHistoryPath); err == nil {
			call.Page.Settle()
			if frontierInside(call.Page.URL()) && call.Page.WaitForFunction(frontierDownloadReady, 10*time.Second) == nil {
				readOlder(readControls(), false)
			}
		}
	}
	return out, nil
}

// FrontierClosedBill confirms that the next statement shows the preceding
// balance was paid. The old bill keeps its own billed amount and dates.
func FrontierClosedBill(statement, next string) (Bill, string) {
	s := readFrontierStatement(statement)
	after := readFrontierStatement(next)
	amount, readable := frontierAmount(statement, frontierAmountLabel, frontierBalanceLabel)
	previous, carried := frontierAmount(next, frontierPrevious)
	payment, paid := frontierAmount(next, frontierPayment)
	if s.key() == "" || s.account != after.account || s.issued >= after.issued ||
		!readable || !carried || !paid || previous.Cmp(amount) != 0 || payment.Abs().Cmp(amount) < 0 {
		return Bill{}, "An older Frontier statement could not be confirmed as paid"
	}
	autopay := frontierAutopay(statement, s.issued)
	due := cmp.Or(frontierStatementDue(statement, s.issued), autopay)
	if due == "" {
		return Bill{}, "An older Frontier statement had no readable payment due date and was skipped"
	}
	return Bill{Subaccount: s.account, ExternalID: s.key(), IssuedOn: s.issued, DueOn: due,
		AmountDue: amount, Currency: "USD", Status: string(domain.BillPaid), AutopayOn: autopay}, ""
}

func frontierSubaccount(account string) Subaccount {
	masked := domain.MaskAccount(account)
	return Subaccount{ExternalID: account, Label: masked + " · Frontier", MaskedNumber: masked}
}

func frontierDocument(bill Bill, pdf []byte) *Document {
	return &Document{Bytes: pdf, ContentType: "application/pdf", Filename: "frontier-" + bill.IssuedOn + ".pdf"}
}

func (m *Frontier) FetchDocument(call Call, bill Bill) (*Document, error) {
	if call.Page == nil || !frontierInside(call.Page.URL()) {
		return nil, ErrNeedsSignIn
	}
	pdf, err := frontierDownloadStatement(call.Ctx, call.Page)
	if err != nil {
		return nil, err
	}
	if readFrontierStatement(frontierStatementText(pdf)).key() != bill.ExternalID {
		return nil, errors.New("Frontier showed a different statement")
	}
	return frontierDocument(bill, pdf), nil
}
