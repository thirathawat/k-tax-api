package api

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"slices"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/thirathawat/k-tax-api/internal/tax"
)

type csvResponse struct {
	Taxes []csvResult `json:"taxes"`
}

type csvResult struct {
	TotalIncome json.Number `json:"totalIncome"`
	Tax         json.Number `json:"tax"`
	Refund      json.Number `json:"taxRefund,omitempty"`
}

func (s server) calculateCSV(c *gin.Context) {
	body, params, ok := readPOST(c, gin.MIMEMultipartPOSTForm)
	if !ok {
		return
	}
	// ParseMediaType merges extended parameters, which could replace the
	// literal boundary. This upload contract only accepts ordinary parameters.
	if strings.Contains(c.GetHeader("Content-Type"), "*") {
		problem(c, http.StatusBadRequest)
		return
	}
	filings, ok := readFilings(body, params["boundary"])
	if !ok {
		problem(c, http.StatusBadRequest)
		return
	}

	policy, err := s.deductions.Load(c.Request.Context())
	if err != nil {
		problem(c, http.StatusServiceUnavailable)
		return
	}
	writeJSON(c, csvResponse{Taxes: calculateRows(filings, policy)})
}

func calculateRows(filings []tax.Filing, policy tax.Deductions) []csvResult {
	taxes := make([]csvResult, len(filings))
	for i, f := range filings {
		result := f.Calculate(policy)
		taxes[i] = csvResult{
			TotalIncome: baht(f.TotalIncome()),
			Tax:         baht(result.Tax),
			Refund:      refundBaht(result.Refund),
		}
	}
	return taxes
}

func readFilings(body []byte, boundary string) ([]tax.Filing, bool) {
	// SetBoundary applies the RFC 2046 grammar that NewReader assumes.
	if err := multipart.NewWriter(io.Discard).SetBoundary(boundary); err != nil {
		return nil, false
	}

	// Terminate any incomplete part headers so NextRawPart returns an extra
	// part instead of the same EOF it returns for a closing delimiter.
	stream := io.MultiReader(bytes.NewReader(body), strings.NewReader("\r\n\r\n"))
	parts := multipart.NewReader(stream, boundary)
	part, err := parts.NextRawPart()
	if err != nil || len(part.Header.Values("Content-Disposition")) != 1 {
		return nil, false
	}
	// Part.FileName strips paths, but the supplied name must match exactly.
	header := part.Header.Get("Content-Disposition")
	// Extended parameters can override the required literal name or filename.
	if strings.Contains(header, "*") {
		return nil, false
	}
	disposition, params, err := mime.ParseMediaType(header)
	if err != nil || disposition != "form-data" || params["name"] != "taxFile" || params["filename"] != "taxes.csv" {
		return nil, false
	}
	data, err := io.ReadAll(part)
	if err != nil {
		return nil, false
	}
	if _, err := parts.NextRawPart(); !errors.Is(err, io.EOF) {
		return nil, false
	}
	return parseCSV(data)
}

func parseCSV(data []byte) ([]tax.Filing, bool) {
	// No field can contain a comma or newline. Reject blank lines (skipped
	// by encoding/csv) and excessive columns before allocating fields.
	columns := [...]string{"totalIncome", "wht", "donation"}
	lines := 0
	for line := range bytes.Lines(data) {
		if bytes.Count(line, []byte(",")) != len(columns)-1 || line[len(line)-1] == '\r' {
			return nil, false
		}
		lines++
	}
	reader := csv.NewReader(bytes.NewReader(data))
	reader.ReuseRecord = true
	header, err := reader.Read()
	if err != nil || !slices.Equal(header, columns[:]) {
		return nil, false
	}

	filings := make([]tax.Filing, 0, lines-1)
	for {
		record, err := reader.Read()
		if errors.Is(err, io.EOF) {
			return filings, len(filings) > 0
		}
		if err != nil {
			return nil, false
		}
		var amounts [len(columns)]tax.Amount
		for i, field := range record {
			amounts[i], err = parseAmount(field)
			if err != nil {
				return nil, false
			}
		}
		f, err := tax.NewFiling(amounts[0], amounts[1])
		if err != nil {
			return nil, false
		}
		f, err = f.WithAllowance(tax.Allowance{Type: tax.Donation, Amount: amounts[2]})
		if err != nil {
			return nil, false
		}
		filings = append(filings, f)
	}
}
