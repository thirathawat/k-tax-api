package tax

import (
	"math"
	"testing"

	"github.com/google/go-cmp/cmp"
)

func TestCalculate(t *testing.T) {
	tests := []struct {
		income  Amount
		tax     Amount
		charges [5]Amount
	}{
		{income: 0, tax: 0},
		{income: 210_000 * Baht, tax: 0},
		{income: 210_000*Baht + 4, tax: 0},
		{income: 210_000*Baht + 5, tax: 1, charges: [5]Amount{0, 1}},
		{income: 500_000 * Baht, tax: 29_000 * Baht, charges: [5]Amount{0, 29_000 * Baht}},
		{income: 560_000 * Baht, tax: 35_000 * Baht, charges: [5]Amount{0, 35_000 * Baht}},
		{income: 560_001 * Baht, tax: 35_000*Baht + 15, charges: [5]Amount{0, 35_000 * Baht, 15}},
		{income: 1_060_000 * Baht, tax: 110_000 * Baht, charges: [5]Amount{0, 35_000 * Baht, 75_000 * Baht}},
		{income: 1_060_001 * Baht, tax: 110_000*Baht + 20, charges: [5]Amount{0, 35_000 * Baht, 75_000 * Baht, 20}},
		{income: 2_060_000 * Baht, tax: 310_000 * Baht, charges: [5]Amount{0, 35_000 * Baht, 75_000 * Baht, 200_000 * Baht}},
		{
			income:  2_060_000*Baht + 10,
			tax:     310_000*Baht + 4,
			charges: [5]Amount{0, 35_000 * Baht, 75_000 * Baht, 200_000 * Baht, 4},
		},
		{
			income:  2_060_001 * Baht,
			tax:     310_000*Baht + 35,
			charges: [5]Amount{0, 35_000 * Baht, 75_000 * Baht, 200_000 * Baht, 35},
		},
		{
			income:  math.MaxInt64,
			tax:     3_228_180_212_858_071_532,
			charges: [5]Amount{0, 35_000 * Baht, 75_000 * Baht, 200_000 * Baht, 3_228_180_212_827_071_532},
		},
	}
	for _, test := range tests {
		f := filingForTest(t, test.income, 0)
		got := f.Calculate(DefaultDeductions())
		want := Result{Tax: test.tax, Levels: wantLevels(test.charges)}
		if diff := cmp.Diff(want, got); diff != "" {
			t.Errorf("Calculate(income %d, defaults) mismatch (-want +got):\n%s", test.income, diff)
		}
	}
}

func TestNewFilingInvalidAmounts(t *testing.T) {
	for _, test := range []struct{ income, wht Amount }{{-1, 0}, {Baht, -1}, {Baht, 101}} {
		if _, err := NewFiling(test.income, test.wht); err == nil {
			t.Errorf("NewFiling(%d, %d) succeeded, want error", test.income, test.wht)
		}
	}
}

func TestCalculateWithholding(t *testing.T) {
	tests := []struct {
		wht    Amount
		tax    Amount
		refund Amount
	}{
		{wht: 25_000 * Baht, tax: 4_000 * Baht},
		{wht: 29_000 * Baht},
		{wht: 29_000*Baht + 1, refund: 1},
		{wht: 500_000 * Baht, refund: 471_000 * Baht},
	}
	for _, test := range tests {
		f := filingForTest(t, 500_000*Baht, test.wht)
		got := f.Calculate(DefaultDeductions())
		want := Result{Tax: test.tax, Refund: test.refund, Levels: wantLevels([5]Amount{0, 29_000 * Baht})}
		if diff := cmp.Diff(want, got); diff != "" {
			t.Errorf("Calculate(wht %d, defaults) mismatch (-want +got):\n%s", test.wht, diff)
		}
	}
}

func TestCalculateAllowances(t *testing.T) {
	custom := Deductions{Personal: 60_000 * Baht, KReceipt: 70_000 * Baht}
	tests := []struct {
		deductions Deductions
		allowances []Allowance
		wantTax    Amount
	}{
		{
			deductions: DefaultDeductions(),
			allowances: []Allowance{{Type: Donation, Amount: 20_000 * Baht}},
			wantTax:    27_000 * Baht,
		},
		{
			deductions: DefaultDeductions(),
			allowances: []Allowance{{Type: Donation, Amount: 200_000 * Baht}},
			wantTax:    19_000 * Baht,
		},
		{
			deductions: DefaultDeductions(),
			allowances: []Allowance{{Type: Donation, Amount: 60_000 * Baht}, {Type: Donation, Amount: 60_000 * Baht}},
			wantTax:    19_000 * Baht,
		},
		{
			deductions: DefaultDeductions(),
			allowances: []Allowance{{Type: Donation, Amount: Baht}, {Type: Donation, Amount: math.MaxInt64}},
			wantTax:    19_000 * Baht,
		},
		{
			deductions: DefaultDeductions(),
			allowances: []Allowance{{Type: "k-receipt", Amount: 200_000 * Baht}, {Type: Donation, Amount: 100_000 * Baht}},
			wantTax:    14_000 * Baht,
		},
		{
			deductions: custom,
			allowances: []Allowance{{Type: "k-receipt", Amount: 10_000 * Baht}, {Type: "k-receipt", Amount: 20_000 * Baht}},
			wantTax:    26_000 * Baht,
		},
		{
			deductions: custom,
			allowances: []Allowance{{Type: "k-receipt", Amount: 40_000 * Baht}, {Type: "k-receipt", Amount: 40_000 * Baht}},
			wantTax:    22_000 * Baht,
		},
		{
			deductions: custom,
			allowances: []Allowance{{Type: "k-receipt", Amount: Baht}, {Type: "k-receipt", Amount: math.MaxInt64}},
			wantTax:    22_000 * Baht,
		},
	}
	for _, test := range tests {
		f := filingForTest(t, 500_000*Baht, 0, test.allowances...)
		got := f.Calculate(test.deductions)
		want := Result{Tax: test.wantTax, Levels: wantLevels([5]Amount{0, test.wantTax})}
		if diff := cmp.Diff(want, got); diff != "" {
			t.Errorf("Calculate(%+v, %+v) mismatch (-want +got):\n%s", test.allowances, test.deductions, diff)
		}
	}
}

func TestWithAllowanceInvalidExpense(t *testing.T) {
	empty := filingForTest(t, 0, 0)
	capped := filingForTest(t, 0, 0, Allowance{Type: Donation, Amount: 100_000 * Baht}, Allowance{Type: "k-receipt", Amount: math.MaxInt64})
	invalid := []Allowance{{Type: Donation, Amount: -1}, {Type: "k-receipt", Amount: -1}, {Type: "personal"}, {}}
	for _, f := range []Filing{empty, capped} {
		for _, allowance := range invalid {
			if _, err := f.WithAllowance(allowance); err == nil {
				t.Errorf("WithAllowance(%+v) on %+v succeeded, want error", allowance, f)
			}
		}
	}
}

func filingForTest(t *testing.T, income, wht Amount, allowances ...Allowance) Filing {
	t.Helper()
	f, err := NewFiling(income, wht)
	if err != nil {
		t.Fatalf("NewFiling(%d, %d): %v", income, wht, err)
	}
	for _, allowance := range allowances {
		f, err = f.WithAllowance(allowance)
		if err != nil {
			t.Fatalf("WithAllowance(%+v) for income %d, wht %d: %v", allowance, income, wht, err)
		}
	}
	return f
}

func wantLevels(charges [5]Amount) [5]Level {
	return [5]Level{
		{Label: "0-150,000", Tax: charges[0]},
		{Label: "150,001-500,000", Tax: charges[1]},
		{Label: "500,001-1,000,000", Tax: charges[2]},
		{Label: "1,000,001-2,000,000", Tax: charges[3]},
		{Label: "2,000,001 ขึ้นไป", Tax: charges[4]},
	}
}
