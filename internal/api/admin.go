package api

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/thirathawat/k-tax-api/internal/tax"
)

// Credentials authenticates administrators of the deduction policy.
type Credentials struct {
	Username string
	Password string
}

func (a Credentials) authenticate(c *gin.Context) {
	if !a.authorized(c.Request) {
		c.Header("WWW-Authenticate", `Basic realm="K-Tax", charset="UTF-8"`)
		problem(c, http.StatusUnauthorized)
	}
}

func (a Credentials) authorized(r *http.Request) bool {
	values := r.Header.Values("Authorization")
	if len(values) != 1 || a.Username == "" || a.Password == "" {
		return false
	}

	// RFC 9110 §11.4 allows one or more spaces. The byte length check
	// excludes non-ASCII spellings that Unicode case folding would accept.
	const basic = "Basic"
	scheme, token, ok := strings.Cut(values[0], " ")
	if !ok || len(scheme) != len(basic) || !strings.EqualFold(scheme, basic) {
		return false
	}
	decoded, err := base64.StdEncoding.DecodeString(strings.TrimLeft(token, " "))
	if err != nil {
		return false
	}
	user, password, ok := strings.Cut(string(decoded), ":")
	if !ok {
		return false
	}

	match := func(got, want string) int {
		gotHash, wantHash := sha256.Sum256([]byte(got)), sha256.Sum256([]byte(want))
		return subtle.ConstantTimeCompare(gotHash[:], wantHash[:])
	}
	return match(user, a.Username)&match(password, a.Password) == 1
}

type personalDeductionResponse struct {
	Amount json.Number `json:"personalDeduction"`
}

type kReceiptResponse struct {
	Amount json.Number `json:"kReceipt"`
}

func (s server) setPersonal(c *gin.Context) {
	amount, ok := updateDeduction(c, tax.ValidPersonal, s.deductions.SetPersonal)
	if ok {
		writeJSON(c, personalDeductionResponse{Amount: amount})
	}
}

func (s server) setKReceipt(c *gin.Context) {
	amount, ok := updateDeduction(c, tax.ValidKReceipt, s.deductions.SetKReceipt)
	if ok {
		writeJSON(c, kReceiptResponse{Amount: amount})
	}
}

func updateDeduction(c *gin.Context, valid func(tax.Amount) bool, save func(context.Context, tax.Amount) error) (json.Number, bool) {
	var input struct {
		Amount *tax.Amount `json:"amount"`
	}
	if !readJSON(c, &input) {
		return "", false
	}
	if input.Amount == nil || !valid(*input.Amount) {
		problem(c, http.StatusBadRequest)
		return "", false
	}
	if !applyPreconditions(c) {
		return "", false
	}

	amount := *input.Amount
	if err := save(c.Request.Context(), amount); err != nil {
		problem(c, http.StatusServiceUnavailable)
		return "", false
	}
	return baht(amount), true
}
