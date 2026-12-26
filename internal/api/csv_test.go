package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/thirathawat/k-tax-api/internal/tax"
)

const (
	uploadPath  = "/tax/calculations/upload-csv"
	uploadMedia = `multipart/form-data; boundary="batch"`
	filePart    = "--batch\r\nContent-Disposition: form-data; name=\"taxFile\"; filename=\"taxes.csv\"\r\n\r\n"
	formEnd     = "\r\n--batch--\r\n"
	csvHeader   = "totalIncome,wht,donation\n"
)

func TestUploadCSV(t *testing.T) {
	example, err := os.ReadFile("../../examples/taxes.csv")
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name, csv string
		policy    tax.Deductions
		want      []any
	}{
		{
			name:   "example",
			csv:    string(example),
			policy: tax.DefaultDeductions(),
			want: []any{
				map[string]any{"totalIncome": json.Number("500000.00"), "tax": json.Number("29000.00")},
				map[string]any{"totalIncome": json.Number("600000.00"), "tax": json.Number("0.00"), "taxRefund": json.Number("2000.00")},
				map[string]any{"totalIncome": json.Number("750000.00"), "tax": json.Number("11250.00")},
			},
		},
		{
			name:   "quoted with updated policy",
			csv:    "totalIncome,wht,donation\r\n\"500000.05\",0,0",
			policy: tax.Deductions{Personal: 70000 * tax.Baht},
			want:   []any{map[string]any{"totalIncome": json.Number("500000.05"), "tax": json.Number("28000.01")}},
		},
		{
			name:   "maximum and one satang refund",
			csv:    csvHeader + "92233720368547758.07,0,0\n500000,29000.01,0",
			policy: tax.DefaultDeductions(),
			want: []any{
				map[string]any{"totalIncome": json.Number("92233720368547758.07"), "tax": json.Number("32281802128580715.32")},
				map[string]any{"totalIncome": json.Number("500000.00"), "tax": json.Number("0.00"), "taxRefund": json.Number("0.01")},
			},
		},
	}
	for _, test := range tests {
		store := &countingPolicy{policyStub: policyStub{policy: test.policy}}
		res := request(New(store, Credentials{}), "POST", uploadPath, uploadMedia, filePart+test.csv+formEnd)
		got, err := decodeMoneyResponse(res.Body)
		if err != nil {
			t.Errorf("POST CSV %s decode: %v", test.name, err)
			continue
		}
		if diff := cmp.Diff(map[string]any{"taxes": test.want}, got); diff != "" || res.Code != 200 {
			t.Errorf("POST CSV %s = %d, want 200 (-want +got):\n%s", test.name, res.Code, diff)
		}
		if got := res.Header().Get("Content-Type"); got != "application/json" {
			t.Errorf("POST CSV %s Content-Type = %q, want application/json", test.name, got)
		}
		if store.loads != 1 {
			t.Errorf("POST CSV %s Load calls = %d, want 1", test.name, store.loads)
		}
	}
}

func TestInvalidCSV(t *testing.T) {
	for _, csv := range []string{
		"", csvHeader, "wht,totalIncome,donation\n0,1,0", "totalIncome,wht,other\n1,0,0",
		"\n" + csvHeader + "1,0,0", csvHeader + "\r\n1,0,0", csvHeader + "1,0,0\n\n",
		csvHeader + ",0,0", csvHeader + "1,,0", csvHeader + "1,0,", csvHeader + "1,0",
		csvHeader + "1,0,0,0", csvHeader + "1,0,\"0", csvHeader + "1,0,0\r",
		csvHeader + "1,0,0\n1,2,0", csvHeader + "1.001,0,0", csvHeader + "1,0,-1",
	} {
		res := request(testHandler(&policyStub{}), "POST", uploadPath, uploadMedia, filePart+csv+formEnd)
		if res.Code != 400 {
			t.Errorf("POST CSV %q = %d, want 400", csv, res.Code)
		}
	}
}

func TestCSVUploadProblems(t *testing.T) {
	const part = filePart + csvHeader + "1,0,0"
	const body = part + formEnd
	tests := []struct {
		name, media, body string
		want              int
	}{
		{"wrong media", "text/csv", body, 415},
		{"missing boundary", "multipart/form-data", body, 400},
		{"missing part", uploadMedia, formEnd, 400},
		{"missing end", uploadMedia, part, 400},
		{"LF preamble marker", uploadMedia, "intro\r\n--batch--\n" + part + "\r\n--batch\r\n", 400},
		{"lone CR on close", uploadMedia, part + "\r\n--batch--\r", 400},
		{"misleading preamble", uploadMedia, "intro\r\n--batch--invalid\r\n" + part + "\r\n--batch\r\n", 400},
		{"truncated delimiter", uploadMedia, part + "\r\n--batch", 400},
		{"truncated extra part", uploadMedia, part + "\r\n--batch\r\n", 400},
		{"wrong name", uploadMedia, strings.Replace(body, "taxFile", "other", 1), 400},
		{"extended filename", uploadMedia, strings.Replace(body, `filename="taxes.csv"`, `filename*=UTF-8''taxes.csv`, 1), 400},
		{"conflicting filename", uploadMedia, strings.Replace(body, `filename="taxes.csv"`, `filename="other.csv"; filename*=UTF-8''taxes.csv`, 1), 400},
		{"continued field", uploadMedia, strings.Replace(body, `name="taxFile"`, `name*0=tax; name*1=File`, 1), 400},
		{"wrong filename", uploadMedia, strings.Replace(body, "taxes.csv", "other.csv", 1), 400},
		{"directory", uploadMedia, strings.Replace(body, "taxes.csv", "dir/taxes.csv", 1), 400},
		{"malformed disposition", uploadMedia, strings.Replace(body, "form-data", "form-data; ??", 1), 400},
		{"duplicate disposition", uploadMedia, strings.Replace(body, "Content-Disposition:", "Content-Disposition: form-data; name=taxFile; filename=taxes.csv\r\nContent-Disposition:", 1), 400},
		{"wrong disposition", uploadMedia, strings.Replace(body, "form-data", "inline", 1), 400},
		{"extra part", uploadMedia, part + "\r\n" + body, 400},
	}
	for _, test := range tests {
		res := request(testHandler(&policyStub{}), "POST", uploadPath, test.media, test.body)
		var got map[string]any
		err := json.Unmarshal(res.Body.Bytes(), &got)
		want := map[string]any{"title": http.StatusText(test.want), "status": float64(test.want)}
		if diff := cmp.Diff(want, got); diff != "" || res.Code != test.want || err != nil {
			t.Errorf("POST CSV %s = %d, %v, want %d (-want +got):\n%s", test.name, res.Code, err, test.want, diff)
		}
		if got := res.Header().Get("Content-Type"); got != "application/problem+json" {
			t.Errorf("POST CSV %s Content-Type = %q, want application/problem+json", test.name, got)
		}
	}
}

func TestCSVUnavailable(t *testing.T) {
	res := request(testHandler(&policyStub{err: errors.New("offline")}), "POST", uploadPath, uploadMedia, filePart+csvHeader+"1,0,0"+formEnd)
	if res.Code != 503 {
		t.Errorf("POST CSV while offline = %d, want 503", res.Code)
	}
}

func TestMultipartBoundary(t *testing.T) {
	maxBoundary := strings.Repeat("b", 70)
	tests := []struct {
		name, boundary, parameters string
		want                       int
	}{
		{name: "maximum length", boundary: maxBoundary, parameters: "boundary=" + maxBoundary, want: 200},
		{name: "quoted with spaces", boundary: "a b", parameters: `boundary="a b"`, want: 200},
		{name: "over maximum", boundary: maxBoundary + "b", parameters: "boundary=" + maxBoundary + "b", want: 400},
		{name: "invalid character", boundary: "a@b", parameters: `boundary="a@b"`, want: 400},
		{name: "trailing space", boundary: "tail ", parameters: `boundary="tail "`, want: 400},
		{name: "extended", boundary: "batch", parameters: "boundary*=UTF-8''batch", want: 400},
		{name: "continuation", boundary: "batch", parameters: "boundary*0=ba; boundary*1=tch", want: 400},
		{name: "overridden", boundary: "batch", parameters: "boundary=other; BOUNDARY*=UTF-8''batch", want: 400},
	}
	handler := testHandler(&policyStub{policy: tax.DefaultDeductions()})
	for _, test := range tests {
		body := strings.ReplaceAll(filePart+csvHeader+"1,0,0"+formEnd, "--batch", "--"+test.boundary)
		res := request(handler, "POST", uploadPath, "multipart/form-data; "+test.parameters, body)
		if res.Code != test.want {
			t.Errorf("POST CSV %s = %d, want %d", test.name, res.Code, test.want)
		}
	}
}

type countingPolicy struct {
	policyStub
	loads int
}

func (s *countingPolicy) Load(ctx context.Context) (tax.Deductions, error) {
	s.loads++
	return s.policyStub.Load(ctx)
}
