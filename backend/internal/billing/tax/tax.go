package tax

import (
	"fmt"
	"math"
	"strconv"
	"strings"
)

// RateBPS stores a percent rate in basis points: 18% is 1800, 2.5% is 250.
type RateBPS int64

const (
	basisPointsPerPercent = int64(100)
	basisPointsPerUnit    = int64(10000)
)

// LineInput describes one GST-taxable bill line.
type LineInput struct {
	TaxableMinor        int64
	GSTRate             RateBPS
	OutletPlaceOfSupply string
	BuyerPlaceOfSupply  string
}

// LineTax is the deterministic tax split for a bill line.
type LineTax struct {
	TaxableMinor   int64
	CGSTRate       RateBPS
	CGSTMinor      int64
	SGSTRate       RateBPS
	SGSTMinor      int64
	IGSTRate       RateBPS
	IGSTMinor      int64
	LineTotalMinor int64
}

// ComputeLine calculates GST for a line using integer minor units only.
func ComputeLine(input LineInput) (LineTax, error) {
	if input.TaxableMinor < 0 {
		return LineTax{}, fmt.Errorf("taxable minor must be non-negative")
	}
	if input.GSTRate < 0 {
		return LineTax{}, fmt.Errorf("GST rate must be non-negative")
	}

	result := LineTax{
		TaxableMinor: input.TaxableMinor,
	}
	if IsIntraState(input.OutletPlaceOfSupply, input.BuyerPlaceOfSupply) {
		cgstRate := input.GSTRate / 2
		sgstRate := input.GSTRate - cgstRate
		cgstMinor, err := PercentOfMinor(input.TaxableMinor, cgstRate)
		if err != nil {
			return LineTax{}, err
		}
		sgstMinor, err := PercentOfMinor(input.TaxableMinor, sgstRate)
		if err != nil {
			return LineTax{}, err
		}
		result.CGSTRate = cgstRate
		result.CGSTMinor = cgstMinor
		result.SGSTRate = sgstRate
		result.SGSTMinor = sgstMinor
	} else {
		igstMinor, err := PercentOfMinor(input.TaxableMinor, input.GSTRate)
		if err != nil {
			return LineTax{}, err
		}
		result.IGSTRate = input.GSTRate
		result.IGSTMinor = igstMinor
	}

	lineTotal, err := SumMinor(result.TaxableMinor, result.CGSTMinor, result.SGSTMinor, result.IGSTMinor)
	if err != nil {
		return LineTax{}, err
	}
	result.LineTotalMinor = lineTotal

	return result, nil
}

// PercentOfMinor returns amount * rate, rounded half-up to the nearest minor unit.
func PercentOfMinor(amountMinor int64, rate RateBPS) (int64, error) {
	if amountMinor < 0 {
		return 0, fmt.Errorf("amount minor must be non-negative")
	}
	if rate < 0 {
		return 0, fmt.Errorf("rate must be non-negative")
	}
	rateValue := int64(rate)
	if amountMinor != 0 && rateValue > math.MaxInt64/amountMinor {
		return 0, fmt.Errorf("percentage calculation overflow")
	}

	product := amountMinor * rateValue
	return (product + basisPointsPerUnit/2) / basisPointsPerUnit, nil
}

// SumMinor adds integer minor-unit values with overflow protection.
func SumMinor(values ...int64) (int64, error) {
	var total int64
	for _, value := range values {
		if value < 0 {
			return 0, fmt.Errorf("money value must be non-negative")
		}
		if value > math.MaxInt64-total {
			return 0, fmt.Errorf("money sum overflow")
		}
		total += value
	}

	return total, nil
}

// RateFromPercent parses a decimal percent into basis points.
func RateFromPercent(value string) (RateBPS, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return 0, fmt.Errorf("rate percent is required")
	}
	if strings.HasPrefix(value, "-") {
		return 0, fmt.Errorf("rate percent must be non-negative")
	}

	parts := strings.Split(value, ".")
	if len(parts) > 2 {
		return 0, fmt.Errorf("invalid rate percent %q", value)
	}
	whole, err := strconv.ParseInt(parts[0], 10, 64)
	if err != nil {
		return 0, fmt.Errorf("invalid rate percent %q: %w", value, err)
	}
	fraction := "00"
	if len(parts) == 2 {
		if len(parts[1]) > 2 {
			return 0, fmt.Errorf("rate percent supports at most two decimal places")
		}
		fraction = (parts[1] + "00")[:2]
	}
	fractionValue, err := strconv.ParseInt(fraction, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("invalid rate percent %q: %w", value, err)
	}
	if whole > (math.MaxInt64-fractionValue)/basisPointsPerPercent {
		return 0, fmt.Errorf("rate percent overflow")
	}

	return RateBPS(whole*basisPointsPerPercent + fractionValue), nil
}

// IsIntraState compares place-of-supply codes. Empty buyer place defaults local.
func IsIntraState(outletPlaceOfSupply string, buyerPlaceOfSupply string) bool {
	outlet := normalizePlaceOfSupply(outletPlaceOfSupply)
	buyer := normalizePlaceOfSupply(buyerPlaceOfSupply)
	if buyer == "" {
		buyer = outlet
	}

	return outlet != "" && outlet == buyer
}

func normalizePlaceOfSupply(value string) string {
	return strings.ToUpper(strings.TrimSpace(value))
}
