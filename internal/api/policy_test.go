package api

import (
	"errors"
	"testing"

	"github.com/thirathawat/k-tax-api/internal/tax"
)

func TestPolicySnapshot(t *testing.T) {
	offline := errors.New("offline")
	tests := []struct {
		name, path, media, body string
		err                     error
		status, loads           int
	}{
		{name: "valid JSON", path: calculationPath, media: "application/json", body: `{"totalIncome":1,"wht":0,"allowances":[]}`, status: 200, loads: 1},
		{name: "valid JSON offline", path: calculationPath, media: "application/json", body: `{"totalIncome":1,"wht":1,"allowances":[{"allowanceType":"k-receipt","amount":0}]}`, err: offline, status: 503, loads: 1},
		{name: "valid CSV offline", path: uploadPath, media: uploadMedia, body: filePart + csvHeader + "1,1,0\n2,0,0" + formEnd, err: offline, status: 503, loads: 1},
		{name: "negative WHT", path: calculationPath, media: "application/json", body: `{"totalIncome":1,"wht":-1,"allowances":[]}`, err: offline, status: 400},
		{name: "excess WHT", path: calculationPath, media: "application/json", body: `{"totalIncome":1,"wht":2,"allowances":[]}`, err: offline, status: 400},
		{name: "missing type", path: calculationPath, media: "application/json", body: `{"totalIncome":1,"wht":0,"allowances":[{"amount":0}]}`, err: offline, status: 400},
		{name: "null type", path: calculationPath, media: "application/json", body: `{"totalIncome":1,"wht":0,"allowances":[{"allowanceType":null,"amount":0}]}`, err: offline, status: 400},
		{name: "empty type", path: calculationPath, media: "application/json", body: `{"totalIncome":1,"wht":0,"allowances":[{"allowanceType":"","amount":0}]}`, err: offline, status: 400},
		{name: "unknown type after valid allowance", path: calculationPath, media: "application/json", body: `{"totalIncome":1,"wht":0,"allowances":[{"allowanceType":"donation","amount":100000},{"allowanceType":"personal","amount":1}]}`, err: offline, status: 400},
		{name: "missing amount", path: calculationPath, media: "application/json", body: `{"totalIncome":1,"wht":0,"allowances":[{"allowanceType":"donation"}]}`, err: offline, status: 400},
		{name: "null amount", path: calculationPath, media: "application/json", body: `{"totalIncome":1,"wht":0,"allowances":[{"allowanceType":"donation","amount":null}]}`, err: offline, status: 400},
		{name: "empty amount", path: calculationPath, media: "application/json", body: `{"totalIncome":1,"wht":0,"allowances":[{"allowanceType":"donation","amount":""}]}`, err: offline, status: 400},
		{name: "negative amount", path: calculationPath, media: "application/json", body: `{"totalIncome":1,"wht":0,"allowances":[{"allowanceType":"donation","amount":-1}]}`, err: offline, status: 400},
		{name: "malformed CSV", path: uploadPath, media: uploadMedia, body: filePart + csvHeader + "1,,0" + formEnd, err: offline, status: 400},
		{name: "CSV excess WHT", path: uploadPath, media: uploadMedia, body: filePart + csvHeader + "1,2,0" + formEnd, err: offline, status: 400},
		{name: "CSV excess WHT on second row", path: uploadPath, media: uploadMedia, body: filePart + csvHeader + "1,0,0\n1,1.01,0" + formEnd, err: offline, status: 400},
	}
	for _, test := range tests {
		store := &countingPolicy{policyStub: policyStub{policy: tax.DefaultDeductions(), err: test.err}}
		res := request(New(store, Credentials{}), "POST", test.path, test.media, test.body)
		if res.Code != test.status || store.loads != test.loads {
			t.Errorf("POST %s = %d with %d loads, want %d with %d loads", test.name, res.Code, store.loads, test.status, test.loads)
		}
	}
}
