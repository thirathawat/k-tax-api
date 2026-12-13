package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"

	jsonv2 "github.com/go-json-experiment/json"
	"github.com/thirathawat/k-tax-api/internal/tax"
)

var amountDecoder = jsonv2.UnmarshalFunc(func(raw []byte, dst *tax.Amount) error {
	amount, err := parseAmount(string(raw))
	if err != nil {
		return err
	}
	*dst = amount
	return nil
})

func parseAmount(s string) (tax.Amount, error) {
	whole, fraction, point := strings.Cut(s, ".")
	if whole == "" || len(fraction) > 2 || (point && fraction == "") {
		return 0, errors.New("invalid monetary amount")
	}
	digits := whole + fraction + strings.Repeat("0", 2-len(fraction))
	n, err := strconv.ParseUint(digits, 10, 63)
	if err != nil {
		return 0, err
	}
	return tax.Amount(n), nil
}

func baht(amount tax.Amount) json.Number {
	return json.Number(fmt.Sprintf("%d.%02d", amount/tax.Baht, amount%tax.Baht))
}

// The empty json.Number lets omitempty drop taxRefund while tax stays numeric
// even when the balance due is zero.
func refundBaht(refund tax.Amount) json.Number {
	if refund <= 0 {
		return ""
	}
	return baht(refund)
}
