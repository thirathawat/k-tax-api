package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"syscall"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/google/go-cmp/cmp"
	"github.com/thirathawat/k-tax-api/internal/tax"
)

func TestServerFailures(t *testing.T) {
	offline := &policyStub{err: errors.New("private database details")}
	broken := &panickingPolicy{cause: errors.New("private panic details")}
	const filing = `{"totalIncome":123456,"wht":0,"allowances":[]}`
	const amount = `{"amount":65432}`
	tests := []struct {
		name, path, body string
		store            Deductions
		status           int
	}{
		{"read error", calculationPath, filing, offline, 503},
		{"save error", personalPath, amount, offline, 503},
		{"read panic", calculationPath, filing, broken, 500},
		{"save panic", personalPath, amount, broken, 500},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			logs := captureLogs(t)
			req := httptest.NewRequest("POST", test.path+"?private=query", strings.NewReader(test.body))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Cookie", "session=private")
			req.SetBasicAuth("user", "pass")
			res := httptest.NewRecorder()
			New(test.store, Credentials{Username: "user", Password: "pass"}).ServeHTTP(res, req)

			if got := res.Header().Get("Cache-Control"); got != "no-store" {
				t.Errorf("ServeHTTP(%s) Cache-Control = %q, want no-store", test.name, got)
			}
			if got := res.Header().Get("Content-Type"); got != "application/problem+json" {
				t.Errorf("ServeHTTP(%s) Content-Type = %q, want application/problem+json", test.name, got)
			}
			var got map[string]any
			err := json.Unmarshal(res.Body.Bytes(), &got)
			want := map[string]any{"title": http.StatusText(test.status), "status": float64(test.status)}
			if diff := cmp.Diff(want, got); diff != "" || err != nil || res.Code != test.status {
				t.Errorf("ServeHTTP(%s) = %d, %v, want %d (-want +got):\n%s", test.name, res.Code, err, test.status, diff)
			}
			fields, err := logFields(logs)
			wantLog := map[string]any{"level": "ERROR", "msg": "HTTP request failed", "route": test.path, "status": float64(test.status)}
			if diff := cmp.Diff(wantLog, fields); diff != "" || err != nil {
				t.Errorf("ServeHTTP(%s) log error = %v (-want +got):\n%s", test.name, err, diff)
			}
		})
	}
}

func TestFailedResponseWrite(t *testing.T) {
	logs := captureLogs(t)
	req := httptest.NewRequest("POST", "/tax%2Fcalculations?private=query", nil)
	res := failedWriter{httptest.NewRecorder()}
	testHandler(&policyStub{}).ServeHTTP(res, req)

	got, err := logFields(logs)
	want := map[string]any{"level": "ERROR", "msg": "failed to write HTTP response", "route": calculationPath, "status": 404.0}
	if diff := cmp.Diff(want, got); diff != "" || err != nil {
		t.Errorf("ServeHTTP(failed 404 write) log error = %v (-want +got):\n%s", err, diff)
	}
}

func TestInterruptedResponse(t *testing.T) {
	panicRecord := httptest.NewRecorder()
	shortRecord := httptest.NewRecorder()
	tests := []struct {
		name    string
		writer  http.ResponseWriter
		record  *httptest.ResponseRecorder
		written int
	}{
		{name: "panic", writer: panickingWriter{panicRecord}, record: panicRecord, written: len("partial")},
		{name: "short write", writer: shortWriter{shortRecord}, record: shortRecord, written: 5},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			logs := captureLogs(t)
			req := httptest.NewRequest("POST", personalPath, strings.NewReader(`{"amount":70000}`))
			req.Header.Set("Content-Type", "application/json")
			req.SetBasicAuth("user", "pass")
			res := test.record
			defer func() {
				// net/http recognizes only the exact abort sentinel.
				if got := recover(); got != any(http.ErrAbortHandler) {
					t.Errorf("ServeHTTP(%s) panic type = %T, want http.ErrAbortHandler", test.name, got)
				}
				if got := res.Body.Len(); got != test.written || res.Code != 200 {
					t.Errorf("ServeHTTP(%s) = %d and %d bytes, want 200 and %d bytes", test.name, res.Code, got, test.written)
				}
				got, err := logFields(logs)
				want := map[string]any{"level": "ERROR", "msg": "failed to write HTTP response", "route": personalPath, "status": 200.0}
				if diff := cmp.Diff(want, got); diff != "" || err != nil {
					t.Errorf("ServeHTTP(%s) log error = %v (-want +got):\n%s", test.name, err, diff)
				}
			}()
			testHandler(&policyStub{}).ServeHTTP(test.writer, req)
		})
	}
}

func TestPanicWritingProblem(t *testing.T) {
	logs := captureLogs(t)
	store := &panickingPolicy{cause: errors.New("private read panic")}
	res := panickingWriter{httptest.NewRecorder()}
	defer func() {
		if got := recover(); got != any(http.ErrAbortHandler) {
			t.Errorf("ServeHTTP(failed recovery) panic type = %T, want http.ErrAbortHandler", got)
		}
		if got := res.Body.String(); got != "partial" || res.Code != 500 {
			t.Errorf("ServeHTTP(failed recovery) = %d %q, want 500 and only the partial body", res.Code, got)
		}
		got, err := logFields(logs)
		want := map[string]any{"level": "ERROR", "msg": "failed to write HTTP response", "route": "/readyz", "status": 500.0}
		if diff := cmp.Diff(want, got); diff != "" || err != nil {
			t.Errorf("ServeHTTP(failed recovery) log error = %v (-want +got):\n%s", err, diff)
		}
	}()
	New(store, Credentials{}).ServeHTTP(res, httptest.NewRequest("GET", "/readyz", nil))
}

func TestConnectionAbort(t *testing.T) {
	for _, cause := range []error{http.ErrAbortHandler, syscall.EPIPE, syscall.ECONNRESET} {
		t.Run(cause.Error(), func(t *testing.T) {
			logs := captureLogs(t)
			var res httptest.ResponseRecorder
			defer func() {
				if got := recover(); got != any(http.ErrAbortHandler) || res.Code != 0 || logs.Len() != 0 {
					t.Errorf("ServeHTTP(%v) panic = %v, status = %d, logs = %q, want http.ErrAbortHandler without response or logs", cause, got, res.Code, logs)
				}
			}()
			New(&panickingPolicy{cause: cause}, Credentials{}).ServeHTTP(&res, httptest.NewRequest("GET", "/readyz", nil))
		})
	}
}

func TestRoutineRequestsAreQuiet(t *testing.T) {
	tests := []struct{ name, method, path string }{
		{name: "healthy", method: "GET", path: "/livez"},
		{name: "unauthorized", method: "POST", path: personalPath},
		{name: "unknown route", method: "GET", path: "/private"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			logs := captureLogs(t)
			request(testHandler(&policyStub{}), test.method, test.path, "", "")
			if logs.Len() != 0 {
				t.Errorf("ServeHTTP(%s %s) logs = %q, want none", test.method, test.path, logs)
			}
		})
	}
}

func captureLogs(t *testing.T) *bytes.Buffer {
	t.Helper()
	var logs bytes.Buffer
	logger, ginWriter := slog.Default(), gin.DefaultErrorWriter
	writer, flags := log.Writer(), log.Flags()
	t.Cleanup(func() {
		slog.SetDefault(logger)
		log.SetOutput(writer)
		log.SetFlags(flags)
		gin.DefaultErrorWriter = ginWriter
	})
	slog.SetDefault(slog.New(slog.NewJSONHandler(&logs, nil)))
	gin.DefaultErrorWriter = &logs
	return &logs
}

func logFields(logs *bytes.Buffer) (map[string]any, error) {
	var fields map[string]any
	err := json.Unmarshal(logs.Bytes(), &fields)
	delete(fields, slog.TimeKey)
	return fields, err
}

type panickingPolicy struct {
	policyStub
	cause error
}

func (s *panickingPolicy) Load(context.Context) (tax.Deductions, error) {
	panic(s.cause)
}

func (s *panickingPolicy) SetPersonal(context.Context, tax.Amount) error {
	panic(s.cause)
}

type failedWriter struct{ *httptest.ResponseRecorder }

func (failedWriter) Write([]byte) (int, error) {
	return 0, errors.New("private write failure")
}

type panickingWriter struct{ *httptest.ResponseRecorder }

func (w panickingWriter) Write([]byte) (int, error) {
	w.Body.WriteString("partial")
	panic("private write panic")
}

type shortWriter struct{ *httptest.ResponseRecorder }

func (w shortWriter) Write(b []byte) (int, error) {
	n, err := w.Body.Write(b[:min(5, len(b))])
	return n, errors.Join(io.ErrShortWrite, err)
}
