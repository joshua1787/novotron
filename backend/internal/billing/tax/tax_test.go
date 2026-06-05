package tax

import (
	"math"
	"testing"
)

func TestComputeLineGSTSplit(t *testing.T) {
	tests := []struct {
		name               string
		input              LineInput
		wantCGSTRate       RateBPS
		wantCGSTMinor      int64
		wantSGSTRate       RateBPS
		wantSGSTMinor      int64
		wantIGSTRate       RateBPS
		wantIGSTMinor      int64
		wantLineTotalMinor int64
	}{
		{
			name: "intra-state 5 percent splits CGST SGST",
			input: LineInput{
				TaxableMinor:        1000,
				GSTRate:             500,
				OutletPlaceOfSupply: "KA",
				BuyerPlaceOfSupply:  "KA",
			},
			wantCGSTRate:       250,
			wantCGSTMinor:      25,
			wantSGSTRate:       250,
			wantSGSTMinor:      25,
			wantLineTotalMinor: 1050,
		},
		{
			name: "inter-state 18 percent uses IGST",
			input: LineInput{
				TaxableMinor:        1000,
				GSTRate:             1800,
				OutletPlaceOfSupply: "KA",
				BuyerPlaceOfSupply:  "MH",
			},
			wantIGSTRate:       1800,
			wantIGSTMinor:      180,
			wantLineTotalMinor: 1180,
		},
		{
			name: "intra-state 12 percent",
			input: LineInput{
				TaxableMinor:        2575,
				GSTRate:             1200,
				OutletPlaceOfSupply: "29",
				BuyerPlaceOfSupply:  "29",
			},
			wantCGSTRate:       600,
			wantCGSTMinor:      155,
			wantSGSTRate:       600,
			wantSGSTMinor:      155,
			wantLineTotalMinor: 2885,
		},
		{
			name: "inter-state 28 percent",
			input: LineInput{
				TaxableMinor:        9999,
				GSTRate:             2800,
				OutletPlaceOfSupply: "KA",
				BuyerPlaceOfSupply:  "TN",
			},
			wantIGSTRate:       2800,
			wantIGSTMinor:      2800,
			wantLineTotalMinor: 12799,
		},
		{
			name: "empty buyer place defaults to intra-state",
			input: LineInput{
				TaxableMinor:        500,
				GSTRate:             500,
				OutletPlaceOfSupply: " ka ",
			},
			wantCGSTRate:       250,
			wantCGSTMinor:      13,
			wantSGSTRate:       250,
			wantSGSTMinor:      13,
			wantLineTotalMinor: 526,
		},
		{
			name: "component rounding can differ from combined rate",
			input: LineInput{
				TaxableMinor:        333,
				GSTRate:             500,
				OutletPlaceOfSupply: "KA",
				BuyerPlaceOfSupply:  "KA",
			},
			wantCGSTRate:       250,
			wantCGSTMinor:      8,
			wantSGSTRate:       250,
			wantSGSTMinor:      8,
			wantLineTotalMinor: 349,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ComputeLine(tt.input)
			if err != nil {
				t.Fatalf("ComputeLine: %v", err)
			}
			if got.TaxableMinor != tt.input.TaxableMinor {
				t.Fatalf("TaxableMinor = %d, want %d", got.TaxableMinor, tt.input.TaxableMinor)
			}
			if got.CGSTRate != tt.wantCGSTRate || got.CGSTMinor != tt.wantCGSTMinor {
				t.Fatalf("CGST = rate %d minor %d, want rate %d minor %d", got.CGSTRate, got.CGSTMinor, tt.wantCGSTRate, tt.wantCGSTMinor)
			}
			if got.SGSTRate != tt.wantSGSTRate || got.SGSTMinor != tt.wantSGSTMinor {
				t.Fatalf("SGST = rate %d minor %d, want rate %d minor %d", got.SGSTRate, got.SGSTMinor, tt.wantSGSTRate, tt.wantSGSTMinor)
			}
			if got.IGSTRate != tt.wantIGSTRate || got.IGSTMinor != tt.wantIGSTMinor {
				t.Fatalf("IGST = rate %d minor %d, want rate %d minor %d", got.IGSTRate, got.IGSTMinor, tt.wantIGSTRate, tt.wantIGSTMinor)
			}
			if got.LineTotalMinor != tt.wantLineTotalMinor {
				t.Fatalf("LineTotalMinor = %d, want %d", got.LineTotalMinor, tt.wantLineTotalMinor)
			}
		})
	}
}

func TestPercentOfMinorRoundsHalfUp(t *testing.T) {
	tests := []struct {
		name        string
		amountMinor int64
		rate        RateBPS
		want        int64
	}{
		{name: "below half", amountMinor: 1, rate: 4999, want: 0},
		{name: "at half", amountMinor: 1, rate: 5000, want: 1},
		{name: "above half", amountMinor: 1, rate: 5001, want: 1},
		{name: "realistic GST rate", amountMinor: 1999, rate: 1800, want: 360},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := PercentOfMinor(tt.amountMinor, tt.rate)
			if err != nil {
				t.Fatalf("PercentOfMinor: %v", err)
			}
			if got != tt.want {
				t.Fatalf("PercentOfMinor = %d, want %d", got, tt.want)
			}
		})
	}
}

func TestRateFromPercent(t *testing.T) {
	tests := []struct {
		input string
		want  RateBPS
	}{
		{input: "0", want: 0},
		{input: "2.5", want: 250},
		{input: "12.00", want: 1200},
		{input: " 18 ", want: 1800},
		{input: "28.5", want: 2850},
	}

	for _, tt := range tests {
		t.Run(tt.input, func(t *testing.T) {
			got, err := RateFromPercent(tt.input)
			if err != nil {
				t.Fatalf("RateFromPercent: %v", err)
			}
			if got != tt.want {
				t.Fatalf("RateFromPercent = %d, want %d", got, tt.want)
			}
		})
	}
}

func TestInvalidMoneyAndRatesRejected(t *testing.T) {
	if _, err := ComputeLine(LineInput{TaxableMinor: -1, GSTRate: 500}); err == nil {
		t.Fatal("ComputeLine negative taxable: expected error")
	}
	if _, err := ComputeLine(LineInput{TaxableMinor: 1, GSTRate: -1}); err == nil {
		t.Fatal("ComputeLine negative rate: expected error")
	}
	if _, err := PercentOfMinor(math.MaxInt64, 2); err == nil {
		t.Fatal("PercentOfMinor overflow: expected error")
	}
	if _, err := RateFromPercent("18.125"); err == nil {
		t.Fatal("RateFromPercent excessive precision: expected error")
	}
	if _, err := RateFromPercent("-5"); err == nil {
		t.Fatal("RateFromPercent negative: expected error")
	}
	if _, err := SumMinor(1, -1); err == nil {
		t.Fatal("SumMinor negative value: expected error")
	}
}
