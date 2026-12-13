package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/thirathawat/k-tax-api/internal/tax"
)

func TestAdminPreconditions(t *testing.T) {
	tests := []struct {
		name   string
		header http.Header
	}{
		{name: "existing", header: http.Header{"If-Match": {" \t* "}}},
		{name: "opaque tags", header: http.Header{"If-None-Match": {`"a,*,b", W/"*"`, `"v3"`}}},
	}
	for _, path := range []string{personalPath, receiptPath} {
		for _, test := range tests {
			store, res := postConditionalUpdate(path, test.header)
			if res.Code != 200 || store.loads != 0 || store.writes != 1 {
				t.Errorf("ServeHTTP(POST %s, %s) = %d with %d loads and %d writes, want 200 with 0 loads and 1 write", path, test.name, res.Code, store.loads, store.writes)
			}
			if res.Header().Get("ETag") != "" || res.Header().Get("Last-Modified") != "" {
				t.Errorf("ServeHTTP(POST %s, %s) returned unexpected validators %v", path, test.name, res.Header())
			}
		}
	}
}

func TestRejectedAdminPreconditions(t *testing.T) {
	tests := []struct {
		name   string
		header http.Header
		status int
	}{
		{name: "strong tag", header: http.Header{"If-Match": {`"v1"`}}, status: 412},
		{name: "weak tag", header: http.Header{"If-Match": {`W/"v1"`}}, status: 412},
		{name: "tag list", header: http.Header{"If-Match": {`"v1", "v2"`, `"*"`}}, status: 412},
		{name: "create only", header: http.Header{"If-None-Match": {"*"}}, status: 412},
		{name: "conflicting", header: http.Header{"If-Match": {"*"}, "If-None-Match": {"*"}}, status: 412},
		{name: "mixed match", header: http.Header{"If-Match": {"*", `"v1"`}}, status: 400},
		{name: "mixed none match", header: http.Header{"If-None-Match": {`"v1", *`}}, status: 400},
		{name: "wildcard on second line", header: http.Header{"If-None-Match": {`"v1"`, "*"}}, status: 400},
		{name: "repeated wildcard", header: http.Header{"If-None-Match": {"*", "*"}}, status: 400},
	}
	for _, path := range []string{personalPath, receiptPath} {
		for _, test := range tests {
			store, res := postConditionalUpdate(path, test.header)
			if store.loads != 0 || store.writes != 0 || store.policy != tax.DefaultDeductions() {
				t.Errorf("ServeHTTP(POST %s, %s) = %d loads and %d writes, policy %+v, want no reads or changes", path, test.name, store.loads, store.writes, store.policy)
			}
			if res.Header().Get("ETag") != "" || res.Header().Get("Last-Modified") != "" {
				t.Errorf("ServeHTTP(POST %s, %s) returned unexpected validators %v", path, test.name, res.Header())
			}
			var got map[string]any
			err := json.Unmarshal(res.Body.Bytes(), &got)
			want := map[string]any{"title": http.StatusText(test.status), "status": float64(test.status)}
			if diff := cmp.Diff(want, got); diff != "" || err != nil || res.Code != test.status || res.Header().Get("Content-Type") != "application/problem+json" {
				t.Errorf("ServeHTTP(POST %s, %s) = %d, %v, %v, want %d problem (-want +got):\n%s", path, test.name, res.Code, res.Header(), err, test.status, diff)
			}
		}
	}
}

func postConditionalUpdate(path string, header http.Header) (*countingPolicy, *httptest.ResponseRecorder) {
	store := &countingPolicy{policyStub: policyStub{policy: tax.DefaultDeductions()}}
	req := httptest.NewRequest("POST", path, strings.NewReader(`{"amount":70000}`))
	req.Header = header.Clone()
	req.Header.Set("Content-Type", "application/json")
	req.SetBasicAuth("user", "pass")
	res := httptest.NewRecorder()
	testHandler(store).ServeHTTP(res, req)
	return store, res
}

func TestAdminPreconditionOrder(t *testing.T) {
	tests := []struct {
		name, password, media, body string
		status                      int
	}{
		{"bad credentials", "wrong", "application/json", `{"amount":70000}`, 401},
		{"wrong media", "pass", "text/plain", `{"amount":70000}`, 415},
		{"invalid JSON", "pass", "application/json", `{"amount":`, 400},
		{"rejected amount", "pass", "application/json", `{"amount":0}`, 400},
	}
	for _, test := range tests {
		store := &policyStub{}
		req := httptest.NewRequest("POST", personalPath, strings.NewReader(test.body))
		req.SetBasicAuth("user", test.password)
		req.Header.Set("Content-Type", test.media)
		req.Header.Set("If-None-Match", "*")
		res := httptest.NewRecorder()
		testHandler(store).ServeHTTP(res, req)
		if res.Code != test.status || store.writes != 0 {
			t.Errorf("ServeHTTP(POST %s, %s) with If-None-Match * = %d with %d writes, want %d with 0 writes", personalPath, test.name, res.Code, store.writes, test.status)
		}
	}
}

func TestProbePreconditions(t *testing.T) {
	tests := []struct {
		path          string
		header        http.Header
		err           error
		status, loads int
	}{
		{path: "/livez", header: http.Header{"If-None-Match": {`*, "v1"`}}, status: 400},
		{path: "/livez", header: http.Header{"If-Match": {`"v1"`}, "If-None-Match": {"*"}}, status: 412},
		{path: "/readyz", header: http.Header{"If-Match": {`W/"v1"`}}, status: 412, loads: 1},
		{path: "/livez", header: http.Header{"If-None-Match": {`"*"`}}, status: 200},
		{path: "/readyz", header: http.Header{"If-None-Match": {"*"}}, err: errors.New("offline"), status: 503, loads: 1},
	}
	for _, method := range []string{"GET", "HEAD"} {
		for _, test := range tests {
			store := &countingPolicy{policyStub: policyStub{err: test.err}}
			req := httptest.NewRequest(method, test.path, nil)
			req.Header = test.header.Clone()
			res := httptest.NewRecorder()
			New(store, Credentials{}).ServeHTTP(res, req)
			if res.Code != test.status || store.loads != test.loads {
				t.Errorf("%s %s %v offline=%t = %d with %d loads, want %d with %d loads", method, test.path, test.header, test.err != nil, res.Code, store.loads, test.status, test.loads)
			}
			if res.Header().Get("ETag") != "" || res.Header().Get("Last-Modified") != "" || res.Header().Get("Cache-Control") != "no-store" {
				t.Errorf("%s %s %v returned unexpected headers %v", method, test.path, test.header, res.Header())
			}
		}
	}
}

func TestNotModifiedProbes(t *testing.T) {
	tests := []struct {
		path   string
		header http.Header
		loads  int
	}{
		{path: "/livez", header: http.Header{"If-None-Match": {"*"}}},
		{path: "/readyz", header: http.Header{"If-Match": {"*"}, "If-None-Match": {" \t* "}}, loads: 1},
	}
	for _, method := range []string{"GET", "HEAD"} {
		for _, test := range tests {
			store := &countingPolicy{}
			req := httptest.NewRequest(method, test.path, nil)
			req.Header = test.header.Clone()
			res := httptest.NewRecorder()
			testHandler(store).ServeHTTP(res, req)
			if res.Code != 304 || res.Body.Len() != 0 || store.loads != test.loads {
				t.Errorf("ServeHTTP(%s %s, %v) = %d with %d bytes and %d loads, want empty 304 with %d loads", method, test.path, test.header, res.Code, res.Body.Len(), store.loads, test.loads)
			}
			if res.Header().Get("ETag") != "" || res.Header().Get("Last-Modified") != "" || res.Header().Get("Cache-Control") != "no-store" || res.Header().Get("Content-Type") != "" {
				t.Errorf("ServeHTTP(%s %s, %v) returned unexpected headers %v", method, test.path, test.header, res.Header())
			}
		}
	}
}

func TestCalculationPreconditionsIgnored(t *testing.T) {
	tests := []struct{ path, media, body string }{
		{calculationPath, "application/json", `{"totalIncome":1,"wht":0,"allowances":[]}`},
		{uploadPath, uploadMedia, filePart + csvHeader + "1,0,0" + formEnd},
	}
	for _, test := range tests {
		req := httptest.NewRequest("POST", test.path, strings.NewReader(test.body))
		req.Header.Set("Content-Type", test.media)
		req.Header.Set("If-Match", `"v1"`)
		req.Header.Set("If-None-Match", "*")
		res := httptest.NewRecorder()
		testHandler(&policyStub{policy: tax.DefaultDeductions()}).ServeHTTP(res, req)
		if res.Code != 200 {
			t.Errorf("POST %s with preconditions = %d, want 200", test.path, res.Code)
		}
	}
}
