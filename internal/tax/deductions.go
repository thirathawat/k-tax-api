package tax

// Deductions holds the policy applied to a filing.
type Deductions struct {
	Personal Amount
	KReceipt Amount
}

// DefaultDeductions returns the initial policy for a new installation.
func DefaultDeductions() Deductions {
	return Deductions{Personal: 60_000 * Baht, KReceipt: 50_000 * Baht}
}

// ValidPersonal reports whether the personal deduction is within the admin limits.
func ValidPersonal(amount Amount) bool {
	return amount > 10_000*Baht && amount <= 100_000*Baht
}

// ValidKReceipt reports whether the K-Receipt limit can be set to amount.
func ValidKReceipt(amount Amount) bool {
	return amount > 0 && amount <= 100_000*Baht
}
