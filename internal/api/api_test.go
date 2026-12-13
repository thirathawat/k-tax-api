package api

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
)

func TestRouteErrors(t *testing.T) {
	tests := []struct {
		method, path, allow string
		status              int
	}{
		{method: "POST", path: "/livez", allow: "GET, HEAD", status: 405},
		{method: "POST", path: "/readyz", allow: "GET, HEAD", status: 405},
		{method: "GET", path: "/readyz", status: 503},
		{method: "GET", path: "/tax%2Fcalculations", status: 404},
		{method: "GET", path: uploadPath, allow: "POST", status: 405},
		{method: "GET", path: calculationPath, allow: "POST", status: 405},
		{method: "GET", path: personalPath, allow: "POST", status: 405},
		{method: "PATCH", path: receiptPath, allow: "POST", status: 405},
		{method: "HEAD", path: calculationPath, allow: "POST", status: 405},
		{method: "POST", path: "/tax/calculations/", status: 404},
		{method: "POST", path: "/tax//calculations", status: 404},
		{method: "POST", path: "/tax%2Fcalculations", status: 404},
		{method: "POST", path: "/admin%2fdeductions/personal", status: 404},
		{method: "POST", path: "/admin/deductions/personal/", status: 404},
	}
	handler := testHandler(&policyStub{err: errors.New("offline")})
	for _, test := range tests {
		res := request(handler, test.method, test.path, "", "")
		if got := res.Header().Get("Allow"); got != test.allow {
			t.Errorf("ServeHTTP(%s %s) Allow = %q, want %q", test.method, test.path, got, test.allow)
		}
		if got := res.Header().Get("Cache-Control"); got != "no-store" {
			t.Errorf("ServeHTTP(%s %s) Cache-Control = %q, want no-store", test.method, test.path, got)
		}
		if got := res.Header().Get("Content-Type"); got != "application/problem+json" {
			t.Errorf("ServeHTTP(%s %s) Content-Type = %q, want application/problem+json", test.method, test.path, got)
		}
		var got map[string]any
		err := json.Unmarshal(res.Body.Bytes(), &got)
		want := map[string]any{"title": http.StatusText(test.status), "status": float64(test.status)}
		if diff := cmp.Diff(want, got); diff != "" || err != nil || res.Code != test.status {
			t.Errorf("ServeHTTP(%s %s) = %d, %v, want %d (-want +got):\n%s", test.method, test.path, res.Code, err, test.status, diff)
		}
	}
}

func TestEncodedUnreservedPath(t *testing.T) {
	const path = "/%6civez"
	res := request(testHandler(&policyStub{}), http.MethodGet, path, "", "")
	if res.Code != http.StatusOK {
		t.Errorf("GET %s = %d, want 200", path, res.Code)
	}
}

func TestOversizedUploadStopsReading(t *testing.T) {
	server := httptest.NewServer(testHandler(&policyStub{}))
	defer server.Close()

	addr := server.Listener.Addr().String()
	conn, err := net.DialTimeout("tcp", addr, 2*time.Second)
	if err != nil {
		t.Fatalf("DialTimeout(%s): %v", addr, err)
	}
	defer func() {
		if err := conn.Close(); err != nil {
			t.Errorf("Close(upload): %v", err)
		}
	}()
	if err := conn.SetDeadline(time.Now().Add(2 * time.Second)); err != nil {
		t.Fatalf("SetDeadline(upload): %v", err)
	}

	// Hold back the last byte. The server already has enough data to reject
	// the upload and must not wait for the client to finish sending it.
	const limit = 1 << 20
	header := "POST %s HTTP/1.1\r\nHost: %s\r\nContent-Type: %s\r\nContent-Length: %d\r\n\r\n"
	if _, err := fmt.Fprintf(conn, header, uploadPath, addr, uploadMedia, limit+2); err != nil {
		t.Fatalf("Write(upload header): %v", err)
	}
	if _, err := io.WriteString(conn, strings.Repeat("a", limit+1)); err != nil {
		t.Fatalf("Write(oversized upload): %v", err)
	}
	res, err := http.ReadResponse(bufio.NewReader(conn), nil)
	if err != nil {
		t.Fatalf("POST oversized upload: %v, want 413 before the final byte", err)
	}
	if err := res.Body.Close(); err != nil {
		t.Errorf("Close(upload response): %v", err)
	}
	if res.StatusCode != http.StatusRequestEntityTooLarge {
		t.Errorf("POST oversized upload = %d, want 413", res.StatusCode)
	}
}

// Decode independently of production structs to catch unknown keys, missing
// fields, quoted amounts and precision lost through floating-point conversion.
func decodeMoneyResponse(body io.Reader) (map[string]any, error) {
	decoder := json.NewDecoder(body)
	decoder.UseNumber()
	var got map[string]any
	if err := decoder.Decode(&got); err != nil {
		return nil, err
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return nil, errors.New("unexpected content after JSON response")
	}
	return got, nil
}
