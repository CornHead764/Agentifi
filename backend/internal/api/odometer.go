package api

import (
	"encoding/json"
	"errors"
	"net/http"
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
// digits as a string.
type OdometerReading struct {
	Value json.Number `json:"value"`
	Unit  string      `json:"unit"`
}

// OdometerResponse is the reading now on record, in whole miles.
type OdometerResponse struct {
	Miles int  `json:"miles"`
	AsOf  Date `json:"as_of"`
}

func recordOdometer(env *Env, w http.ResponseWriter, r *http.Request, feed store.OdometerFeed) error {
	var body OdometerReading
	if err := decodeBody(r, &body); err != nil {
		return err
	}
	if body.Unit != domain.UnitMiles && body.Unit != domain.UnitKilometres {
		return errInvalid("enum", []string{"body", "unit"}, `unit must be "km" or "mi"`)
	}
	value, err := decimal.NewFromString(body.Value.String())
	if err != nil {
		return errInvalid("decimal_parsing", []string{"body", "value"}, "value must be a number")
	}
	miles, ok := domain.OdometerMiles(value, body.Unit)
	if !ok {
		return errInvalid("out_of_range", []string{"body", "value"},
			"value must be a reading above zero that an odometer can show")
	}
	today := domain.DateOf(env.now())
	if err := service.NewOdometer(env.DB).Record(
		r.Context(), feed.SpaceID, feed.AccountID, miles, today); err != nil {
		return err
	}
	return writeJSON(w, http.StatusOK, OdometerResponse{Miles: miles, AsOf: Date(today)})
}

// OdometerFeedResponse says whether a vehicle has a feed token and when it was
// last used. Never the token.
type OdometerFeedResponse struct {
	Active     bool       `json:"active"`
	CreatedAt  *time.Time `json:"created_at"`
	LastUsedAt *time.Time `json:"last_used_at"`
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
	return writeJSON(w, http.StatusOK, OdometerFeedResponse{
		Active: true, CreatedAt: &feed.CreatedAt, LastUsedAt: feed.LastUsedAt,
	})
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
