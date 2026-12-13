package api

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"testing/iotest"

	"github.com/google/go-cmp/cmp"
	"github.com/thirathawat/k-tax-api/internal/tax"
)

func TestRejectedRepresentations(t *testing.T) {
	const amount = `{"amount":70000}`
	var compressed bytes.Buffer
	gz := gzip.NewWriter(&compressed)
	if _, err := io.WriteString(gz, amount); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name, path       string
		header           http.Header
		body             io.Reader
		status           int
		accept, encoding string
	}{
		{name: "multiple types", path: personalPath, header: http.Header{"Content-Type": {"application/json", "text/plain"}}, body: strings.NewReader(amount), status: 400},
		{name: "repeated identical type", path: receiptPath, header: http.Header{"Content-Type": {"application/json", "application/json"}}, body: strings.NewReader(amount), status: 400},
		{name: "gzip", path: personalPath, header: http.Header{"Content-Type": {"application/json"}, "Content-Encoding": {"gzip"}}, body: &compressed, status: 415, encoding: "identity"},
		{name: "mislabeled", path: receiptPath, header: http.Header{"Content-Type": {"application/json"}, "Content-Encoding": {"gzip"}}, body: strings.NewReader(amount), status: 415, encoding: "identity"},
		{name: "coding list", path: calculationPath, header: http.Header{"Content-Type": {"application/json"}, "Content-Encoding": {"identity, br"}}, body: strings.NewReader("{}"), status: 415, encoding: "identity"},
		{name: "multiple codings", path: uploadPath, header: http.Header{"Content-Type": {uploadMedia}, "Content-Encoding": {"identity", "gzip"}}, body: strings.NewReader(""), status: 415, encoding: "identity"},
		{name: "wrong JSON type", path: calculationPath, header: http.Header{"Content-Type": {"text/plain"}}, body: strings.NewReader("{}"), status: 415, accept: "application/json"},
		{name: "missing form type", path: uploadPath, body: strings.NewReader(""), header: http.Header{}, status: 415, accept: "multipart/form-data"},
		{name: "read timeout", path: calculationPath, header: http.Header{"Content-Type": {"application/json"}}, body: iotest.ErrReader(os.ErrDeadlineExceeded), status: 408},
		{name: "truncated", path: calculationPath, header: http.Header{"Content-Type": {"application/json"}}, body: iotest.ErrReader(io.ErrUnexpectedEOF), status: 400},
	}
	for _, test := range tests {
		store := &countingPolicy{policyStub: policyStub{policy: tax.DefaultDeductions()}}
		req := httptest.NewRequest(http.MethodPost, test.path, test.body)
		req.Header = test.header.Clone()
		req.SetBasicAuth("user", "pass")
		res := httptest.NewRecorder()
		testHandler(store).ServeHTTP(res, req)

		var got map[string]any
		err := json.Unmarshal(res.Body.Bytes(), &got)
		want := map[string]any{"title": http.StatusText(test.status), "status": float64(test.status)}
		if diff := cmp.Diff(want, got); diff != "" || err != nil || res.Code != test.status {
			t.Errorf("ServeHTTP(%s) = %d, %v, want %d (-want +got):\n%s", test.name, res.Code, err, test.status, diff)
		}
		if got := res.Header().Get("Accept"); got != test.accept {
			t.Errorf("ServeHTTP(%s) Accept = %q, want %q", test.name, got, test.accept)
		}
		if got := res.Header().Get("Accept-Encoding"); got != test.encoding {
			t.Errorf("ServeHTTP(%s) Accept-Encoding = %q, want %q", test.name, got, test.encoding)
		}
		if store.loads != 0 || store.policy != tax.DefaultDeductions() {
			t.Errorf("ServeHTTP(%s) = %d loads, policy %+v, want no loads or changes", test.name, store.loads, store.policy)
		}
	}
}

func TestIdentityEncoding(t *testing.T) {
	const body = `{"totalIncome":1,"wht":0,"allowances":[]}`
	for _, coding := range []string{"identity", "IDENTITY", " , identity, "} {
		req := httptest.NewRequest("POST", calculationPath, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Content-Encoding", coding)
		res := httptest.NewRecorder()
		testHandler(&policyStub{policy: tax.DefaultDeductions()}).ServeHTTP(res, req)
		if res.Code != 200 {
			t.Errorf("ServeHTTP(Content-Encoding %q) = %d, want 200", coding, res.Code)
		}
	}
}

func TestContentTooLarge(t *testing.T) {
	const limit = 1 << 20
	const csvBody = filePart + csvHeader + "1,0,0" + formEnd
	tests := []struct {
		name, path, media, body string
	}{
		{name: "JSON", path: calculationPath, media: "application/json", body: strings.Repeat(" ", limit+1)},
		{name: "multipart framing", path: uploadPath, media: uploadMedia, body: filePart + strings.Repeat("0", limit-1) + formEnd},
		{name: "multipart epilogue", path: uploadPath, media: uploadMedia, body: csvBody + strings.Repeat(" ", limit)},
	}
	for _, test := range tests {
		res := request(testHandler(&policyStub{}), "POST", test.path, test.media, test.body)
		var got map[string]any
		err := json.Unmarshal(res.Body.Bytes(), &got)
		want := map[string]any{"status": 413.0, "title": "Content Too Large"}
		if diff := cmp.Diff(want, got); diff != "" || err != nil || res.Code != 413 {
			t.Errorf("POST oversized %s = %d, %v, want 413 (-want +got):\n%s", test.name, res.Code, err, diff)
		}
		if got := res.Header().Get("Content-Type"); got != "application/problem+json" {
			t.Errorf("POST oversized %s Content-Type = %q, want application/problem+json", test.name, got)
		}
	}
}

func TestBodyAtLimit(t *testing.T) {
	const body = `{"totalIncome":0,"wht":0,"allowances":[]}`
	input := body + strings.Repeat(" ", 1<<20-len(body))
	res := request(testHandler(&policyStub{policy: tax.DefaultDeductions()}), "POST", calculationPath, "application/json", input)
	if res.Code != 200 {
		t.Errorf("POST 1 MiB JSON = %d, want 200", res.Code)
	}
}
