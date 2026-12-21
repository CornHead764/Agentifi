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

// The units an odometer feed may report in.
const (
	UnitMiles      = "mi"
	UnitKilometres = "km"
)

var kilometresPerMile = decimal.RequireFromString("1.609344")

// maxOdometerMiles is past any car's odometer.
const maxOdometerMiles = 9_999_999

// OdometerMiles is a reported reading in whole miles, to the nearest. False
// for an unknown unit, or a reading that is not above zero or that no car
// could show.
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
	if !value.IsPositive() || value.GreaterThan(decimal.NewFromInt(maxOdometerMiles)) {
		return 0, false
	}
	return int(value.Round(0).IntPart()), true
}
