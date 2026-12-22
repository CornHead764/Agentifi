package domain

import "github.com/shopspring/decimal"

// ExactReadingDays is how long an odometer reading stands as read. From that
// age on, a car with an annual mileage is estimated from it.
const ExactReadingDays = 30

// ProjectedMileage is what the odometer says on a day, and whether that is an
// estimate. The estimate is always taken from the reading itself, linearly,
// so one never builds on another. A milesPerYear of zero is real (a car in
// storage), hence the flag rather than a sentinel.
func ProjectedMileage(
	reading int, readOn Date, milesPerYear int, hasRate bool, on Date,
) (miles int, estimated bool) {
	if !hasRate || readOn.IsZero() {
		return reading, false
	}
	days := DaysBetween(readOn, on)
	if days < ExactReadingDays {
		return reading, false
	}
	return reading + milesPerYear*days/365, true
}

// MaxMilesPerDay is further than a car is driven in a day.
const MaxMilesPerDay = 1000

// HighestPlausibleReading is the most an odometer could show on a day, given
// its last reading. The reading's date has no time of day, so its own day
// counts in full, which is also what lets a same-day drive through. False when
// the reading has no date to measure from.
func HighestPlausibleReading(reading int, readOn, on Date) (int, bool) {
	if readOn.IsZero() {
		return 0, false
	}
	return reading + MaxMilesPerDay*(max(DaysBetween(readOn, on), 0)+1), true
}

// The units an odometer feed may report in.
const (
	UnitMiles      = "mi"
	UnitKilometres = "km"
)

var kilometresPerMile = decimal.RequireFromString("1.609344")

// maxOdometerMiles is past any car's odometer.
const maxOdometerMiles = 9_999_999

// OdometerMiles is a reported reading in whole miles, to the nearest. False
// for an unknown unit, or a reading that is not at least a mile or that no
// car could show.
func OdometerMiles(value Rate, unit string) (int, bool) {
	// Bounded before any arithmetic: 1e999999999 is a short string and an
	// enormous number.
	if value.Exponent() > 7 || value.Exponent() < -40 {
		return 0, false
	}
	switch unit {
	case UnitMiles:
	case UnitKilometres:
		value = value.Div(kilometresPerMile)
	default:
		return 0, false
	}
	value = value.Round(0)
	if !value.IsPositive() || value.GreaterThan(decimal.NewFromInt(maxOdometerMiles)) {
		return 0, false
	}
	return int(value.IntPart()), true
}
