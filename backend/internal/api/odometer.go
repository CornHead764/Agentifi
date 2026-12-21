package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/shopspring/decimal"

	"github.com/CornHead764/agentifi/backend/internal/auth"
	"github.com/CornHead764/agentifi/backend/internal/domain"
	"github.com/CornHead764/agentifi/backend/internal/service"
	"github.com/CornHead764/agentifi/backend/internal/store"
)

// The odometer feed: something on the local network that knows a car's exact
// reading, such as a home automation server, sends it here. The token names one
// vehicle and can do nothing else (docs/operations.md, "Odometer feed").

func init() {
	RegisterFeed(Resource{Prefix: "/odometer", Routes: func(rt *Routes) {
		rt.Feed(http.MethodPost, "/", recordOdometer)
	}})
}

var errNotLocalNetwork = errors.New("api: a feed request from off the local network")

// presentedFeed resolves the request's bearer token to the vehicle it names.
func (e *Env) presentedFeed(r *http.Request) (store.OdometerFeed, error) {
	raw := bearerToken(r)
	if raw == "" {
		return store.OdometerFeed{}, auth.ErrInvalidCredentials
	}
	feed, err := e.DB.UseOdometerFeed(r.Context(), auth.HashToken(raw))
	if isNotFound(err) {
		return store.OdometerFeed{}, auth.ErrInvalidCredentials
	}
	return feed, err
}

// OdometerReading is what a feed sends. Value is a JSON number, or the same
// digits as a string; it is kept raw so that a refusal can say what came.
type OdometerReading struct {
	Value json.RawMessage `json:"value"`
	Unit  string          `json:"unit"`
}

// miles is the reading in whole miles, or the reason it is not one.
func (o OdometerReading) miles() (int, error) {
	refuse := func(kind, reason string) (int, error) {
		return 0, errInvalid(kind, []string{"body", "value"}, "%s", reason)
	}
	switch sent := o.sent(); {
	case len(o.Value) == 0:
		return refuse("missing", "no value was sent")
	case sent == "null":
		return refuse("missing", "the value was null")
	case o.Unit != domain.UnitMiles && o.Unit != domain.UnitKilometres:
		return 0, errInvalid("enum", []string{"body", "unit"}, `the unit must be "km" or "mi"`)
	default:
		value, err := decimal.NewFromString(sent)
		if err != nil {
			return refuse("decimal_parsing", "the value is not a number")
		}
		if value.Sign() <= 0 {
			return refuse("out_of_range", "an odometer reading must be above zero")
		}
		miles, ok := domain.OdometerMiles(value, o.Unit)
		if !ok {
			return refuse("out_of_range", "no odometer shows that reading")
		}
		return miles, nil
	}
}

// sent is the value as it came, out of its quotes if it was a string.
func (o OdometerReading) sent() string {
	var text string
	if json.Unmarshal(o.Value, &text) == nil && len(o.Value) > 0 && o.Value[0] == '"' {
		return strings.TrimSpace(text)
	}
	return string(o.Value)
}

// refusedReading is a reading the feed's owner should hear about: its body
// carries the reason as one sentence beside the usual detail.
type refusedReading struct {
	error
	reason string
}

func (e *refusedReading) Unwrap() error { return e.error }

// maxRejectedLength bounds what is kept of a refused value or unit.
const maxRejectedLength = 40

func cutShort(text string) string {
	if runes := []rune(text); len(runes) > maxRejectedLength {
		return string(runes[:maxRejectedLength]) + "…"
	}
	return text
}

// OdometerResponse is the reading now on record, in whole miles.
type OdometerResponse struct {
	Miles int  `json:"miles"`
	AsOf  Date `json:"as_of"`
}

func recordOdometer(env *Env, w http.ResponseWriter, r *http.Request, feed store.OdometerFeed) error {
	var body OdometerReading
	today := domain.DateOf(env.now())
	miles := 0
	err := decodeBody(r, &body)
	if err == nil {
		miles, err = body.miles()
	}
	if err == nil {
		err = service.NewOdometer(env.DB).Record(r.Context(), feed.SpaceID, feed.AccountID, miles, today)
	}
	if err != nil {
		return rejectReading(r.Context(), env, feed, body, err)
	}
	return writeJSON(w, http.StatusOK, OdometerResponse{Miles: miles, AsOf: Date(today)})
}

// rejectReading keeps a reading that was refused for what it says, and answers
// with the reason. Any other error passes through.
func rejectReading(
	ctx context.Context, env *Env, feed store.OdometerFeed, body OdometerReading, err error,
) error {
	var malformed *invalid
	var implausible *service.ImplausibleReading
	reason := ""
	switch {
	case errors.As(err, &malformed):
		reason = malformed.Msg
	case errors.As(err, &implausible):
		reason = implausible.Reason
		if implausible.WentBack {
			err = errConflictCode("odometer_went_back", "%s", reason)
		} else {
			err = errInvalid("implausible", []string{"body", "value"}, "%s", reason)
		}
	default:
		return err
	}
	if saveErr := env.DB.RejectOdometerReading(ctx, feed.SpaceID, feed.AccountID, store.RejectedReading{
		Value: cutShort(body.sent()), Unit: cutShort(body.Unit), Reason: reason, At: env.now(),
	}); saveErr != nil {
		return saveErr
	}
	return &refusedReading{error: err, reason: reason}
}

// OdometerFeedResponse says whether a vehicle has a feed token and when it was
// last used. Never the token.
type OdometerFeedResponse struct {
	Active     bool       `json:"active"`
	CreatedAt  *time.Time `json:"created_at"`
	LastUsedAt *time.Time `json:"last_used_at"`
	// Rejected is the last reading that was refused, and null when none was.
	Rejected *RejectedReadingResponse `json:"rejected"`
}

// RejectedReadingResponse is a refused reading, its value and unit as sent.
type RejectedReadingResponse struct {
	Value  string    `json:"value"`
	Unit   string    `json:"unit"`
	Reason string    `json:"reason"`
	At     time.Time `json:"at"`
}

// OdometerFeedTokenResponse carries the token, once: only its digest is kept.
type OdometerFeedTokenResponse struct {
	Token string `json:"token"`
}

func readOdometerFeed(env *Env, w http.ResponseWriter, r *http.Request, sp auth.SpaceContext) error {
	account, err := liveAccount(r, env, sp)
	if err != nil {
		return err
	}
	feed, err := env.DB.GetOdometerFeed(r.Context(), sp.ID(), account.ID)
	if isNotFound(err) {
		return writeJSON(w, http.StatusOK, OdometerFeedResponse{})
	}
	if err != nil {
		return err
	}
	out := OdometerFeedResponse{Active: true, CreatedAt: &feed.CreatedAt, LastUsedAt: feed.LastUsedAt}
	if feed.Rejected != nil {
		rejected := RejectedReadingResponse(*feed.Rejected)
		out.Rejected = &rejected
	}
	return writeJSON(w, http.StatusOK, out)
}

func replaceOdometerFeed(env *Env, w http.ResponseWriter, r *http.Request, sp auth.SpaceContext) error {
	account, err := liveAccount(r, env, sp)
	if err != nil {
		return err
	}
	token, err := service.NewOdometer(env.DB).IssueToken(r.Context(), sp.ID(), account)
	if err != nil {
		return err
	}
	return writeJSON(w, http.StatusCreated, OdometerFeedTokenResponse{Token: token})
}

func deleteOdometerFeed(env *Env, w http.ResponseWriter, r *http.Request, sp auth.SpaceContext) error {
	account, err := liveAccount(r, env, sp)
	if err != nil {
		return err
	}
	if err := env.DB.DeleteOdometerFeed(r.Context(), sp.ID(), account.ID); err != nil && !isNotFound(err) {
		return err
	}
	return writeNoContent(w)
}
