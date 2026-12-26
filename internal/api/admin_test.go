package api

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/thirathawat/k-tax-api/internal/tax"
)

const receiptPath = "/admin/deductions/k-receipt"

const personalPath = "/admin/deductions/personal"

func TestUpdateDeduction(t *testing.T) {
	tests := []struct {
		path, input, field string
		output             json.Number
		policy             tax.Deductions
	}{
		{path: personalPath, input: "10000.01", field: "personalDeduction", output: "10000.01", policy: tax.Deductions{Personal: 1_000_001, KReceipt: 5_000_000}},
		{path: personalPath, input: "70000", field: "personalDeduction", output: "70000.00", policy: tax.Deductions{Personal: 7_000_000, KReceipt: 5_000_000}},
		{path: personalPath, input: "100000", field: "personalDeduction", output: "100000.00", policy: tax.Deductions{Personal: 10_000_000, KReceipt: 5_000_000}},
		{path: receiptPath, input: "0.01", field: "kReceipt", output: "0.01", policy: tax.Deductions{Personal: 6_000_000, KReceipt: 1}},
		{path: receiptPath, input: "70000", field: "kReceipt", output: "70000.00", policy: tax.Deductions{Personal: 6_000_000, KReceipt: 7_000_000}},
		{path: receiptPath, input: "100000", field: "kReceipt", output: "100000.00", policy: tax.Deductions{Personal: 6_000_000, KReceipt: 10_000_000}},
	}
	for _, test := range tests {
		store := &policyStub{policy: tax.DefaultDeductions()}
		res := update(testHandler(store), test.path, test.input, basicAuth("user:pass"))
		got, err := decodeMoneyResponse(res.Body)
		if err != nil {
			t.Errorf("POST %s %s decode: %v", test.path, test.input, err)
			continue
		}
		if got := res.Header().Get("Content-Type"); got != "application/json" {
			t.Errorf("POST %s %s Content-Type = %q, want application/json", test.path, test.input, got)
		}
		want := map[string]any{test.field: test.output}
		if diff := cmp.Diff(want, got); diff != "" || res.Code != 200 {
			t.Errorf("POST %s %s = %d, want 200 (-want +got):\n%s", test.path, test.input, res.Code, diff)
		}
		if got := store.policy; got != test.policy {
			t.Errorf("POST %s %s stored %+v, want %+v", test.path, test.input, got, test.policy)
		}
	}
}

func TestInvalidDeduction(t *testing.T) {
	tests := []struct {
		path    string
		amounts []string
	}{
		{path: personalPath, amounts: []string{"-1", "0", "10000", "100000.01", "null", "1.234"}},
		{path: receiptPath, amounts: []string{"-1", "0", "100000.01", "null"}},
	}
	for _, test := range tests {
		for _, amount := range test.amounts {
			store := &policyStub{policy: tax.DefaultDeductions()}
			res := update(testHandler(store), test.path, amount, basicAuth("user:pass"))
			if res.Code != 400 || store.policy != tax.DefaultDeductions() {
				t.Errorf("POST %s %s = %d, %+v, want 400 and unchanged policy", test.path, amount, res.Code, store.policy)
			}
		}
	}
}

func TestUnconfiguredAdmin(t *testing.T) {
	for _, config := range []Credentials{{Username: "user"}, {Password: "pass"}} {
		req := httptest.NewRequest("POST", personalPath, nil)
		req.SetBasicAuth(config.Username, config.Password)
		if config.authorized(req) {
			t.Errorf("authorized(missing username %t, missing password %t) = true, want false", config.Username == "", config.Password == "")
		}
	}
}

func TestCalculationAfterUpdate(t *testing.T) {
	tests := []struct {
		path, body, field string
		before, after     json.Number
	}{
		{
			path:   personalPath,
			body:   `{"totalIncome":500000,"wht":0,"allowances":[]}`,
			field:  "tax",
			before: "29000.00",
			after:  "28000.00",
		},
		{
			path:   receiptPath,
			body:   `{"totalIncome":500000,"wht":15000,"allowances":[{"allowanceType":"donation","amount":100000},{"allowanceType":"k-receipt","amount":200000}]}`,
			field:  "taxRefund",
			before: "1000.00",
			after:  "3000.00",
		},
	}
	for _, test := range tests {
		store := &policyStub{policy: tax.DefaultDeductions()}
		handler := testHandler(store)
		before := request(handler, "POST", calculationPath, "application/json", test.body)
		saved := update(handler, test.path, "70000", basicAuth("user:pass"))
		if saved.Code != 200 {
			t.Errorf("POST %s update to 70000 = %d, want 200", test.path, saved.Code)
		}
		after := request(handler, "POST", calculationPath, "application/json", test.body)

		for _, phase := range []struct {
			name     string
			response *httptest.ResponseRecorder
			want     json.Number
		}{
			{name: "before", response: before, want: test.before},
			{name: "after", response: after, want: test.after},
		} {
			got, err := decodeMoneyResponse(phase.response.Body)
			if err != nil || phase.response.Code != 200 || got[test.field] != phase.want {
				t.Errorf("POST calculation %s %s update = %d, %v, %v, want 200 with %s %v", phase.name, test.path, phase.response.Code, got, err, test.field, phase.want)
			}
		}
	}
}

func TestAdminBasicAuth(t *testing.T) {
	admin := Credentials{Username: "user", Password: "one:two"}
	token := base64.StdEncoding.EncodeToString([]byte("user:one:two"))
	for _, path := range []string{personalPath, receiptPath} {
		store := &policyStub{policy: tax.DefaultDeductions()}
		res := update(New(store, admin), path, "70000", "bAsIc   "+token)
		if res.Code != 200 || store.writes != 1 {
			t.Errorf("POST %s with mixed case and multiple spaces = %d, %d writes, want 200 and one write", path, res.Code, store.writes)
		}
	}
}

func TestUnauthorized(t *testing.T) {
	valid := basicAuth("user:pass")
	token := strings.TrimPrefix(valid, "Basic ")
	tests := []struct {
		name   string
		values []string
	}{
		{name: "missing"},
		{name: "wrong username", values: []string{basicAuth("other:pass")}},
		{name: "wrong password", values: []string{basicAuth("user:other")}},
		{name: "missing colon", values: []string{basicAuth("user")}},
		{name: "invalid base64", values: []string{valid + "!"}},
		{name: "other scheme", values: []string{"Other " + token}},
		{name: "non-ASCII scheme", values: []string{"Ba\u017fic " + token}},
		{name: "missing token", values: []string{"Basic"}},
		{name: "missing space", values: []string{"Basic" + token}},
		{name: "tab", values: []string{"Basic\t" + token}},
		{name: "space and tab", values: []string{"Basic \t" + token}},
		{name: "duplicate", values: []string{valid, valid}},
		{name: "conflicting", values: []string{valid, basicAuth("user:other")}},
		{name: "combined", values: []string{valid + ", " + valid}},
	}
	for _, path := range []string{personalPath, receiptPath} {
		for _, test := range tests {
			store := &policyStub{policy: tax.DefaultDeductions()}
			res := update(testHandler(store), path, "70000", test.values...)
			if res.Code != 401 || store.writes != 0 || store.policy != tax.DefaultDeductions() {
				t.Errorf("POST %s with %s = %d, %d writes, %+v, want 401 and unchanged policy", path, test.name, res.Code, store.writes, store.policy)
			}
			if res.Header().Get("WWW-Authenticate") != `Basic realm="K-Tax", charset="UTF-8"` {
				t.Errorf("POST %s with %s returned an incorrect Basic challenge", path, test.name)
			}
		}
	}
}

func TestUnavailable(t *testing.T) {
	store := &policyStub{err: errors.New("offline")}
	read := request(testHandler(store), "POST", calculationPath, "application/json", `{"totalIncome":1,"wht":0,"allowances":[]}`)
	if read.Code != 503 {
		t.Errorf("POST calculation while offline = %d, want 503", read.Code)
	}
	for _, path := range []string{personalPath, receiptPath} {
		write := update(testHandler(store), path, "70000", basicAuth("user:pass"))
		if write.Code != 503 {
			t.Errorf("POST %s while offline = %d, want 503", path, write.Code)
		}
	}
}

type policyStub struct {
	policy tax.Deductions
	err    error
	writes int
}

func (s *policyStub) Load(context.Context) (tax.Deductions, error) {
	return s.policy, s.err
}

func (s *policyStub) SetPersonal(_ context.Context, amount tax.Amount) error {
	s.writes++
	if s.err != nil {
		return s.err
	}
	s.policy.Personal = amount
	return nil
}

func (s *policyStub) SetKReceipt(_ context.Context, amount tax.Amount) error {
	s.writes++
	if s.err != nil {
		return s.err
	}
	s.policy.KReceipt = amount
	return nil
}

func testHandler(store Deductions) http.Handler {
	return New(store, Credentials{Username: "user", Password: "pass"})
}

func basicAuth(userPass string) string {
	return "Basic " + base64.StdEncoding.EncodeToString([]byte(userPass))
}

func update(handler http.Handler, path, amount string, authorization ...string) *httptest.ResponseRecorder {
	req := httptest.NewRequest("POST", path, strings.NewReader(`{"amount":`+amount+`}`))
	req.Header.Set("Content-Type", "application/json")
	for _, value := range authorization {
		req.Header.Add("Authorization", value)
	}
	res := httptest.NewRecorder()
	handler.ServeHTTP(res, req)
	return res
}
