package domain

import (
	"testing"

	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
)

// The expected values are docs/calculations.md, "A car's odometer".

func TestARecentReadingStandsAsRead(t *testing.T) {
	for _, age := range []int{0, 1, 29} {
		miles, estimated := ProjectedMileage(30_000, valToday.AddDays(-age), 14_600, true, valToday)
		require.Equal(t, 30_000, miles, "%d days old", age)
		require.False(t, estimated, "%d days old", age)
	}
}

func TestAReadingThirtyDaysOldIsEstimatedFrom(t *testing.T) {
	// 14,600 a year is 40 a day.
	miles, estimated := ProjectedMileage(30_000, valToday.AddDays(-30), 14_600, true, valToday)
	require.Equal(t, 31_200, miles)
	require.True(t, estimated)
}

func TestEachEstimateIsTakenFromTheReading(t *testing.T) {
	readOn := valToday.AddDays(-365)
	for days, want := range map[int]int{60: 32_400, 90: 33_600, 365: 44_600} {
		miles, _ := ProjectedMileage(30_000, readOn, 14_600, true, readOn.AddDays(days))
		require.Equal(t, want, miles, "%d days on", days)
	}
}

func TestANewReadingReplacesTheEstimateEvenWhenLower(t *testing.T) {
	estimate, _ := ProjectedMileage(30_000, valToday.AddDays(-100), 14_600, true, valToday)
	require.Equal(t, 34_000, estimate)

	miles, estimated := ProjectedMileage(32_000, valToday, 14_600, true, valToday)
	require.Equal(t, 32_000, miles)
	require.False(t, estimated)
	miles, _ = ProjectedMileage(32_000, valToday, 14_600, true, valToday.AddDays(30))
	require.Equal(t, 33_200, miles)
}

func TestAReadingWithNoAnnualRateOrDateIsNotEstimated(t *testing.T) {
	for name, one := range map[string]struct {
		readOn  Date
		hasRate bool
	}{
		"no rate": {valToday.AddDays(-900), false},
		"no date": {Date{}, true},
		"future":  {valToday.AddDays(133), true},
	} {
		miles, estimated := ProjectedMileage(30_000, one.readOn, 14_600, one.hasRate, valToday)
		require.Equal(t, 30_000, miles, name)
		require.False(t, estimated, name)
	}
	// A car in storage: a rate of zero is a rate.
	miles, _ := ProjectedMileage(30_000, valToday.AddDays(-900), 0, true, valToday)
	require.Equal(t, 30_000, miles)
}

func TestAnOdometerReadingIsKeptInWholeMiles(t *testing.T) {
	for _, one := range []struct {
		value, unit string
		want        int
	}{
		{"1609.344", UnitKilometres, 1000},
		{"50000", UnitKilometres, 31069}, // 31068.56
		{"31068.559611866700", UnitMiles, 31069},
		{"31068.4", UnitMiles, 31068},
	} {
		got, ok := OdometerMiles(decimal.RequireFromString(one.value), one.unit)
		require.True(t, ok, one.value)
		require.Equal(t, one.want, got, "%s %s", one.value, one.unit)
	}
}

func TestTheHighestPlausibleReadingGrowsWithTheDays(t *testing.T) {
	// 1,000 miles for the reading's own day and for each day since.
	for age, want := range map[int]int{0: 31_000, 1: 32_000, 10: 41_000, -3: 31_000} {
		highest, known := HighestPlausibleReading(30_000, valToday.AddDays(-age), valToday)
		require.True(t, known)
		require.Equal(t, want, highest, "%d days old", age)
	}
	_, known := HighestPlausibleReading(30_000, Date{}, valToday)
	require.False(t, known)
}

func TestAReadingNoOdometerShowsIsRefused(t *testing.T) {
	for _, value := range []string{"0", "0.4", "-5", "10000000", "1e999999999", "1e-999999999"} {
		_, ok := OdometerMiles(decimal.RequireFromString(value), UnitMiles)
		require.False(t, ok, value)
	}
	_, ok := OdometerMiles(decimal.RequireFromString("100"), "furlong")
	require.False(t, ok)
}
