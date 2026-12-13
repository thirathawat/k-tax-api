package api

import (
	"encoding/json"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/thirathawat/k-tax-api/internal/tax"
)

type calculationRequest struct {
	TotalIncome *tax.Amount `json:"totalIncome"`
	WHT         *tax.Amount `json:"wht"`
	Allowances  []struct {
		Type   string      `json:"allowanceType"`
		Amount *tax.Amount `json:"amount"`
	} `json:"allowances"`
}

func (r calculationRequest) toFiling() (tax.Filing, bool) {
	if r.TotalIncome == nil || r.WHT == nil || r.Allowances == nil {
		return tax.Filing{}, false
	}

	f, err := tax.NewFiling(*r.TotalIncome, *r.WHT)
	if err != nil {
		return tax.Filing{}, false
	}
	for _, allowance := range r.Allowances {
		if allowance.Amount == nil {
			return tax.Filing{}, false
		}
		f, err = f.WithAllowance(tax.Allowance{Type: allowance.Type, Amount: *allowance.Amount})
		if err != nil {
			return tax.Filing{}, false
		}
	}
	return f, true
}

type calculationResponse struct {
	Tax    json.Number                                `json:"tax"`
	Levels [len(tax.Result{}.Levels)]taxLevelResponse `json:"taxLevel"`
	Refund json.Number                                `json:"taxRefund,omitempty"`
}

type taxLevelResponse struct {
	Level string      `json:"level"`
	Tax   json.Number `json:"tax"`
}

func (s server) calculate(c *gin.Context) {
	var input calculationRequest
	if !readJSON(c, &input) {
		return
	}
	f, ok := input.toFiling()
	if !ok {
		problem(c, http.StatusBadRequest)
		return
	}

	policy, err := s.deductions.Load(c.Request.Context())
	if err != nil {
		problem(c, http.StatusServiceUnavailable)
		return
	}
	writeJSON(c, newCalculationResponse(f.Calculate(policy)))
}

func newCalculationResponse(result tax.Result) calculationResponse {
	response := calculationResponse{Tax: baht(result.Tax), Refund: refundBaht(result.Refund)}
	for i, level := range result.Levels {
		response.Levels[i] = taxLevelResponse{Level: level.Label, Tax: baht(level.Tax)}
	}
	return response
}
