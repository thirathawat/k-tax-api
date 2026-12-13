// Package tax calculates K-Tax liabilities for tax year 2567.
package tax

import (
	"errors"
	"math"
)

// Amount represents money in satang.
type Amount int64

// Baht is the number of satang in one baht.
const Baht Amount = 100

// Allowance is one declared expense eligible for a deduction.
type Allowance struct {
	Type   string
	Amount Amount
}

// Donation identifies a charitable contribution.
const Donation = "donation"

// Result reports the tax due or refundable after withholding.
type Result struct {
	Tax    Amount
	Refund Amount
	Levels [5]Level
}

// Level shows the tax charged in a single bracket before withholding.
type Level struct {
	Label string
	Tax   Amount
}

// Filing holds one taxpayer's validated amounts before policy deductions.
type Filing struct {
	totalIncome Amount
	wht         Amount
	donations   Amount
	kReceipts   Amount
}

// NewFiling validates income and withholding before any allowances are applied.
func NewFiling(totalIncome, wht Amount) (Filing, error) {
	if totalIncome < 0 {
		return Filing{}, errors.New("total income must be nonnegative")
	}
	if wht < 0 || wht > totalIncome {
		return Filing{}, errors.New("wht must be between zero and total income")
	}
	return Filing{totalIncome: totalIncome, wht: wht}, nil
}

// WithAllowance returns a copy of f with one more validated expense.
func (f Filing) WithAllowance(allowance Allowance) (Filing, error) {
	if allowance.Amount < 0 {
		return Filing{}, errors.New("allowance amount must be nonnegative")
	}
	switch allowance.Type {
	case Donation:
		const donationLimit = 100_000 * Baht
		f.donations += min(allowance.Amount, donationLimit-f.donations)
	case "k-receipt":
		// Saturate the sum to prevent overflow before the policy limit is known.
		f.kReceipts += min(allowance.Amount, math.MaxInt64-f.kReceipts)
	default:
		return Filing{}, errors.New("unknown allowance type")
	}
	return f, nil
}

// TotalIncome returns the income declared before deductions.
func (f Filing) TotalIncome() Amount {
	return f.totalIncome
}

// Calculate applies progressive rates and rounds half a satang up.
func (f Filing) Calculate(deductions Deductions) Result {
	kReceipts := min(f.kReceipts, deductions.KReceipt)
	taxable := max(f.totalIncome-deductions.Personal-f.donations-kReceipts, 0)
	brackets := [...]struct {
		label   string
		upper   Amount
		percent Amount
	}{
		{label: "0-150,000", upper: 150_000 * Baht, percent: 0},
		{label: "150,001-500,000", upper: 500_000 * Baht, percent: 10},
		{label: "500,001-1,000,000", upper: 1_000_000 * Baht, percent: 15},
		{label: "1,000,001-2,000,000", upper: 2_000_000 * Baht, percent: 20},
		{label: "2,000,001 ขึ้นไป", upper: math.MaxInt64, percent: 35},
	}

	var levels [len(brackets)]Level
	var lower, total Amount
	for i, bracket := range brackets {
		portion := max(min(taxable, bracket.upper)-lower, 0)
		// Split before multiplying so even the largest income fits in int64.
		charge := portion/100*bracket.percent + (portion%100*bracket.percent+50)/100
		levels[i] = Level{Label: bracket.label, Tax: charge}
		total += charge
		lower = bracket.upper
	}
	net := total - f.wht
	return Result{Tax: max(net, 0), Refund: max(-net, 0), Levels: levels}
}
