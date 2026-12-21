package api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/CornHead764/agentifi/backend/internal/config"
	"github.com/CornHead764/agentifi/backend/internal/domain"
	"github.com/CornHead764/agentifi/backend/internal/store"
)

const (
	feedProxy  = "172.30.0.2:41000"
	feedDevice = "10.1.2.3"
)

// feedCar is a car with a feed, on a server behind one trusted proxy.
type feedCar struct {
	l     *ledger
	id    string
	token string
}

func newFeedCar(t *testing.T) *feedCar {
	t.Helper()
	l := buildLedger(t)
	l.env.Cfg.TrustedProxies = []string{"172.30.0.2/32"}
	l.env.Cfg.OdometerFeedNetworks = strings.Split(config.PrivateNetworks, ",")
	car := &feedCar{l: l, id: newAccount(l, "Car 1", "asset", "vehicle", "18000.00")}
	car.token = l.alex.post("/accounts/"+car.id+"/odometer-feed", nil).
		requireStatus(http.StatusCreated).json()["token"].(string)
	return car
}

// send posts a reading as the proxy passes one on from a device on the LAN.
func (c *feedCar) send(body string, with ...func(*http.Request)) *response {
	c.l.t.Helper()
	r := httptest.NewRequest(http.MethodPost, "/odometer", strings.NewReader(body))
	r.RemoteAddr = feedProxy
	r.Header.Set("X-Forwarded-For", feedDevice)
	r.Header.Set("Authorization", "Bearer "+c.token)
	for _, change := range with {
		change(r)
	}
	recorder := httptest.NewRecorder()
	RouterFor(c.l.env).ServeHTTP(recorder, r)
	return &response{t: c.l.t, ResponseRecorder: recorder}
}

func (c *feedCar) stored() store.Account {
	c.l.t.Helper()
	account, err := c.l.env.DB.GetAccount(c.l.t.Context(),
		store.SpaceIDOf(c.l.id("space")), uuid.MustParse(c.id))
	require.NoError(c.l.t, err)
	return account
}

func (c *feedCar) onDay(day domain.Date) {
	c.l.env.Now = func() time.Time { return day.Time().Add(12 * time.Hour) }
}

func TestAFeedRecordsAnExactReading(t *testing.T) {
	t.Parallel()
	car := newFeedCar(t)
	day := domain.NewDate(2026, time.March, 10)
	car.onDay(day)

	body := car.send(`{"value": 50000, "unit": "km"}`).requireStatus(http.StatusOK).json()
	require.Equal(t, map[string]any{"miles": float64(31069), "as_of": "2026-03-10"}, body)
	require.Equal(t, 31069, car.stored().VehicleMileage)
	require.Equal(t, day, car.stored().MileageAsOf)

	car.send(`{"value": "31100.25", "unit": "mi"}`).requireStatus(http.StatusOK)
	require.Equal(t, 31100, car.stored().VehicleMileage)
}

func TestARepeatedReadingOnlyMovesItsDate(t *testing.T) {
	t.Parallel()
	car := newFeedCar(t)
	car.onDay(domain.NewDate(2026, time.March, 10))
	car.send(`{"value": 50000, "unit": "km"}`).requireStatus(http.StatusOK)
	first := car.stored()
	car.send(`{"value": 50000, "unit": "km"}`).requireStatus(http.StatusOK)
	require.Equal(t, first, car.stored(), "the same reading on the same day writes nothing")

	// A parked car still reporting its reading is not estimated upwards.
	later := domain.NewDate(2026, time.May, 10)
	car.onDay(later)
	car.send(`{"value": 50000, "unit": "km"}`).requireStatus(http.StatusOK)
	require.Equal(t, 31069, car.stored().VehicleMileage)
	require.Equal(t, later, car.stored().MileageAsOf)
}

func TestAReadingBelowTheLastExactOneIsRefused(t *testing.T) {
	t.Parallel()
	car := newFeedCar(t)
	car.send(`{"value": 40000, "unit": "mi"}`).requireStatus(http.StatusOK)
	body := car.send(`{"value": 39999, "unit": "mi"}`).requireStatus(http.StatusConflict).json()
	require.Equal(t, "odometer_went_back", body["code"])
	require.Equal(t, 40000, car.stored().VehicleMileage)
}

func TestAReadingBelowAnEstimateIsTaken(t *testing.T) {
	t.Parallel()
	car := newFeedCar(t)
	car.onDay(domain.NewDate(2026, time.June, 9))
	// 100 days at 40 miles a day.
	listed := car.l.alex.patch("/accounts/"+car.id, map[string]any{
		"vehicle_mileage": 30000, "vehicle_mileage_as_of": "2026-03-01", "vehicle_miles_per_year": 14600,
	}).requireStatus(http.StatusOK).json()
	require.Equal(t, float64(34000), listed["vehicle_mileage_estimate"])

	car.send(`{"value": 32000, "unit": "mi"}`).requireStatus(http.StatusOK)
	listed = listedAccount(car.l, car.id)
	require.Equal(t, float64(32000), listed["vehicle_mileage"])
	require.Nil(t, listed["vehicle_mileage_estimate"])
}

func TestAFeedLeavesThePriceOnItsMonthlySchedule(t *testing.T) {
	t.Parallel()
	car := newFeedCar(t)
	account := car.stored()
	valuedAt := time.Date(2026, time.June, 1, 12, 0, 0, 0, time.UTC)
	account.ValuedAt = &valuedAt
	require.NoError(t, car.l.env.DB.UpdateAccount(t.Context(), account.SpaceID, &account))

	car.send(`{"value": 40000, "unit": "mi"}`).requireStatus(http.StatusOK)
	require.NotNil(t, car.stored().ValuedAt)
}

func TestAMalformedReadingIsRefused(t *testing.T) {
	t.Parallel()
	car := newFeedCar(t)
	for _, body := range []string{
		`{"value": 40000}`, `{"value": 40000, "unit": "miles"}`, `{"unit": "km"}`,
		`{"value": "unavailable", "unit": "km"}`, `{"value": 0, "unit": "km"}`,
		`{"value": -1, "unit": "km"}`, `{"value": 1e999999999, "unit": "mi"}`,
	} {
		car.send(body).requireStatus(http.StatusUnprocessableEntity)
	}
	require.False(t, car.stored().HasVehicleMileage)
}

func TestAFeedIsAnsweredOnlyOnTheLocalNetwork(t *testing.T) {
	t.Parallel()
	car := newFeedCar(t)
	header := func(name, value string) func(*http.Request) {
		return func(r *http.Request) { r.Header.Set(name, value) }
	}
	from := func(peer string, forwarded ...string) func(*http.Request) {
		return func(r *http.Request) {
			r.RemoteAddr = peer
			r.Header.Del("X-Forwarded-For")
			for _, one := range forwarded {
				r.Header.Add("X-Forwarded-For", one)
			}
		}
	}
	const reading = `{"value": 40000, "unit": "mi"}`
	for name, change := range map[string]func(*http.Request){
		"device through the proxy": from(feedProxy, feedDevice),
		"device straight to it":    from(feedDevice + ":5000"),
		"over IPv6":                from("[fd00::3]:5000"),
	} {
		require.Equal(t, http.StatusOK, car.send(reading, change).Code, name)
	}
	for name, change := range map[string]func(*http.Request){
		"public client":                     from("203.0.113.9:5000"),
		"public client through the proxy":   from(feedProxy, "203.0.113.9"),
		"internet client through two":       from(feedProxy, "203.0.113.9, 10.1.9.9"),
		"local client through two":          from(feedProxy, feedDevice+", 10.1.9.9"),
		"two header lines":                  from(feedProxy, feedDevice, "10.1.9.9"),
		"proxy that names nobody":           from(feedProxy),
		"private proxy that is not trusted": from("10.1.9.9:5000", "203.0.113.9"),
		"a tunnel":                          header("Cf-Connecting-Ip", "203.0.113.9"),
		"a Forwarded header":                header("Forwarded", "for=203.0.113.9"),
	} {
		require.Equal(t, http.StatusForbidden, car.send(reading, change).Code, name)
	}
	for _, name := range proxyHeaders {
		unlisted := func(r *http.Request) {
			from("10.1.9.9:5000")(r)
			r.Header.Set(name, "203.0.113.9")
		}
		require.Equal(t, http.StatusForbidden, car.send(reading, unlisted).Code,
			"a proxy that is not trusted, known by its %s", name)
	}

	// Refused before the token is read, so nobody outside can test one.
	car.token = "wrong"
	car.send(reading, from("203.0.113.9:5000")).requireStatus(http.StatusForbidden)

	car.l.env.Cfg.OdometerFeedNetworks = []string{"10.1.2.3/32"}
	car.send(reading, from(feedProxy, "10.1.2.4")).requireStatus(http.StatusForbidden)
}

func TestAFeedTokenIsRequiredAndDoesNothingElse(t *testing.T) {
	t.Parallel()
	car := newFeedCar(t)
	const reading = `{"value": 40000, "unit": "mi"}`

	good, session := car.token, car.l.alex.token
	for _, token := range []string{"", "wrong", session} {
		car.token = token
		car.send(reading).requireStatus(http.StatusUnauthorized)
	}
	require.False(t, car.stored().HasVehicleMileage)

	outsider := &client{t: t, env: car.l.env, handler: RouterFor(car.l.env), token: good}
	outsider.get("/accounts").requireStatus(http.StatusUnauthorized)

	// A new token ends the last one, and removing the feed ends that.
	path := "/accounts/" + car.id + "/odometer-feed"
	next := car.l.alex.post(path, nil).requireStatus(http.StatusCreated).json()["token"].(string)
	car.token = good
	car.send(reading).requireStatus(http.StatusUnauthorized)
	car.token = next
	require.Nil(t, car.l.alex.get(path).requireStatus(http.StatusOK).json()["last_used_at"])
	car.send(reading).requireStatus(http.StatusOK)
	require.NotNil(t, car.l.alex.get(path).requireStatus(http.StatusOK).json()["last_used_at"])
	car.l.alex.del(path).requireStatus(http.StatusNoContent)
	car.send(reading).requireStatus(http.StatusUnauthorized)
	require.Equal(t, false, car.l.alex.get(path).requireStatus(http.StatusOK).json()["active"])
}

func TestOnlyALiveVehicleTakesAFeed(t *testing.T) {
	t.Parallel()
	car := newFeedCar(t)
	house := newAccount(car.l, "House 1", "asset", "real_estate", "300000.00")
	car.l.alex.post("/accounts/"+house+"/odometer-feed", nil).requireStatus(http.StatusConflict)

	car.l.alex.del("/accounts/" + car.id).requireStatus(http.StatusNoContent)
	car.send(`{"value": 40000, "unit": "mi"}`).requireStatus(http.StatusConflict)
}

func TestTheAssistantCannotMintAFeedToken(t *testing.T) {
	t.Parallel()
	require.Error(t, refuseDeniedPath("/accounts/8c6b1f33-0000-4000-8000-000000000001/odometer-feed"))
	for _, route := range dispatchableRoutes() {
		require.False(t, feedPrefixes[route.Prefix], route.Path())
	}
}
