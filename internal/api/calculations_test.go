package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/thirathawat/k-tax-api/internal/tax"
)

const calculationPath = "/tax/calculations"

func TestCalculation(t *testing.T) {
	const repeated = `{"totalIncome":570000.05,"wht":20000.02,"allowances":[
		{"allowanceType":"k-receipt","amount":1},
		{"allowanceType":"donation","amount":1},
		{"allowanceType":"k-receipt","amount":92233720368547758.07},
		{"allowanceType":"donation","amount":92233720368547758.07}
	]}`
	refund := map[string]any{
		"tax":       json.Number("0.00"),
		"taxRefund": json.Number("1000.01"),
		"taxLevel":  wantLevels([5]json.Number{"0.00", "19000.01", "0.00", "0.00", "0.00"}),
	}
	standard := wantLevels([5]json.Number{"0.00", "29000.00", "0.00", "0.00", "0.00"})
	tests := []struct {
		name, body string
		policy     tax.Deductions
		want       map[string]any
	}{
		{
			name:   "capped donation",
			body:   `{"totalIncome":500000.05,"wht":20000.02,"allowances":[{"allowanceType":"donation","amount":200000}]}`,
			policy: tax.DefaultDeductions(),
			want:   refund,
		},
		{
			name:   "combined caps",
			body:   repeated,
			policy: tax.Deductions{Personal: 60_000 * tax.Baht, KReceipt: 70_000 * tax.Baht},
			want:   refund,
		},
		{
			name:   "no allowances",
			body:   `{"totalIncome":500000,"wht":0,"allowances":[]}`,
			policy: tax.DefaultDeductions(),
			want:   map[string]any{"tax": json.Number("29000.00"), "taxLevel": standard},
		},
		{
			name:   "exact withholding",
			body:   `{"totalIncome":500000,"wht":29000,"allowances":[]}`,
			policy: tax.DefaultDeductions(),
			want:   map[string]any{"tax": json.Number("0.00"), "taxLevel": standard},
		},
		{
			name:   "one satang refund",
			body:   `{"totalIncome":500000,"wht":29000.01,"allowances":[]}`,
			policy: tax.DefaultDeductions(),
			want:   map[string]any{"tax": json.Number("0.00"), "taxLevel": standard, "taxRefund": json.Number("0.01")},
		},
		{
			name:   "maximum income",
			body:   `{"totalIncome":92233720368547758.07,"wht":0,"allowances":[]}`,
			policy: tax.DefaultDeductions(),
			want: map[string]any{
				"tax":      json.Number("32281802128580715.32"),
				"taxLevel": wantLevels([5]json.Number{"0.00", "35000.00", "75000.00", "200000.00", "32281802128270715.32"}),
			},
		},
	}
	for _, test := range tests {
		store := &countingPolicy{policyStub: policyStub{policy: test.policy}}
		res := request(New(store, Credentials{}), http.MethodPost, calculationPath, "application/json; charset=utf-8", test.body)
		got, err := decodeMoneyResponse(res.Body)
		if err != nil {
			t.Errorf("POST calculation %s decode: %v", test.name, err)
			continue
		}
		if diff := cmp.Diff(test.want, got); diff != "" || res.Code != 200 || store.loads != 1 {
			t.Errorf("POST calculation %s = %d with %d policy reads, want 200 with one read (-want +got):\n%s", test.name, res.Code, store.loads, diff)
		}
		if got := res.Header().Get("Content-Type"); got != "application/json" {
			t.Errorf("POST calculation %s Content-Type = %q, want application/json", test.name, got)
		}
		if got := res.Header().Get("Cache-Control"); got != "no-store" {
			t.Errorf("POST calculation %s Cache-Control = %q, want no-store", test.name, got)
		}
	}
}

func TestInvalidCalculation(t *testing.T) {
	for _, body := range []string{
		`{}`, `null`, `{"totalIncome":1,"wht":0}`,
		`{"totalIncome":1,"wht":0,"allowances":null}`,
		`{"wht":0,"allowances":[]}`,
		`{"totalIncome":1,"allowances":[]}`,
		`{"totalIncome":1,"wht":null,"allowances":[]}`,
		`{"totalIncome":1e3,"wht":0,"allowances":[]}`,
		`{"totalIncome":1,"wht":0,"allowances":[{"allowanceType":"donation","amount":null}]}`,
		`{"totalIncome":1,"wht":0,"allowances":[{"allowanceType":"donation"}]}`,
		`{"totalIncome":1,"wht":2,"allowances":[]}`,
		`{"totalIncome":1,"wht":0,"allowances":[]}{}`,
		`{"totalIncome":1,"wht":0,"wht":1,"allowances":[]}`,
		`{"totalIncome":1,"wht":0,"allowances":[],"extra":0}`,
		`{"totalIncome":1,"wht":"0","allowances":[]}`,
		`{"totalIncome":1,"wht":0.001,"allowances":[]}`,
		`{"totalIncome":92233720368547758.08,"wht":0,"allowances":[]}`,
	} {
		res := request(testHandler(&policyStub{policy: tax.DefaultDeductions()}), http.MethodPost, calculationPath, "application/json", body)
		if res.Code != 400 {
			t.Errorf("POST %q = %d, want 400", body, res.Code)
		}
	}
}

func TestProblems(t *testing.T) {
	tests := []struct {
		method, path, media, body string
		want                      int
	}{
		{method: "POST", path: "/unknown", want: 404},
		{method: "POST", path: calculationPath, media: "text/plain", want: 415},
		{method: "POST", path: calculationPath, media: "application/json", body: "{}", want: 400},
	}
	for _, test := range tests {
		res := request(testHandler(&policyStub{policy: tax.DefaultDeductions()}), test.method, test.path, test.media, test.body)
		var got map[string]any
		err := json.Unmarshal(res.Body.Bytes(), &got)
		want := map[string]any{"title": http.StatusText(test.want), "status": float64(test.want)}
		if diff := cmp.Diff(want, got); diff != "" || res.Code != test.want || err != nil {
			t.Errorf("ServeHTTP(%s %s) (%s, %d bytes) = %d, %v, want %d (-want +got):\n%s", test.method, test.path, test.media, len(test.body), res.Code, err, test.want, diff)
		}
		if got := res.Header().Get("Content-Type"); got != "application/problem+json" {
			t.Errorf("ServeHTTP(%s %s) (%s, %d bytes) Content-Type = %q, want application/problem+json", test.method, test.path, test.media, len(test.body), got)
		}
	}
}

func wantLevels(charges [5]json.Number) []any {
	return []any{
		map[string]any{"level": "0-150,000", "tax": charges[0]},
		map[string]any{"level": "150,001-500,000", "tax": charges[1]},
		map[string]any{"level": "500,001-1,000,000", "tax": charges[2]},
		map[string]any{"level": "1,000,001-2,000,000", "tax": charges[3]},
		map[string]any{"level": "2,000,001 ขึ้นไป", "tax": charges[4]},
	}
}

func request(handler http.Handler, method, path, media, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", media)
	res := httptest.NewRecorder()
	handler.ServeHTTP(res, req)
	return res
}
