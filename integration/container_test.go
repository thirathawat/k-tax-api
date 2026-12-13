package integration_test

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

func TestContainerDrainsCalculationOnSIGTERM(t *testing.T) {
	project := os.Getenv("TEST_COMPOSE_PROJECT")
	if project == "" {
		t.Skip("set TEST_COMPOSE_PROJECT to run the container test with the CI database")
	}

	id := runDocker(t, "create", "--pull=never", "--read-only", "--cap-drop=ALL",
		"--network", project+"_default", "--publish", "127.0.0.1::8080",
		"--env", "PORT=8080", "--env", "ADMIN_USERNAME=test", "--env", "ADMIN_PASSWORD=test",
		"--env", "DATABASE_URL=postgres://postgres:postgres@postgres:5432/ci_check?sslmode=disable",
		"--", project+":ci")
	defer runDocker(t, "rm", "--force", id)
	if user := runDocker(t, "inspect", "--format", "{{.Config.User}}", id); user != "65532:65532" {
		t.Fatalf("docker inspect user = %q, want 65532:65532", user)
	}
	runDocker(t, "start", id)
	addr := runDocker(t, "port", id, "8080/tcp")
	waitReady(t, addr)

	conn, err := net.DialTimeout("tcp", addr, 3*time.Second)
	if err != nil {
		t.Fatalf("dial %s: %v", addr, err)
	}
	defer func() {
		if err := conn.Close(); err != nil {
			t.Errorf("close calculation connection: %v", err)
		}
	}()
	if err := conn.SetDeadline(time.Now().Add(15 * time.Second)); err != nil {
		t.Fatalf("set calculation deadline: %v", err)
	}

	// Go sends 100 Continue when the handler starts reading the request body.
	const body = `{"totalIncome":5000,"wht":123,"allowances":[]}`
	_, err = fmt.Fprintf(conn, "POST /tax/calculations HTTP/1.1\r\nHost: %s\r\nContent-Type: application/json\r\nContent-Length: %d\r\nExpect: 100-continue\r\nConnection: close\r\n\r\n", addr, len(body))
	if err != nil {
		t.Fatalf("write calculation headers: %v", err)
	}
	reader := bufio.NewReader(conn)
	interim, err := http.ReadResponse(reader, nil)
	if err != nil {
		t.Fatalf("read 100 Continue: %v", err)
	}
	if err := interim.Body.Close(); err != nil {
		t.Fatalf("close interim response: %v", err)
	}
	if interim.StatusCode != http.StatusContinue {
		t.Fatalf("POST /tax/calculations before body = %s, want 100 Continue", interim.Status)
	}

	// Keep the request active until the process acknowledges the signal.
	if _, err := io.WriteString(conn, body[:len(body)-1]); err != nil {
		t.Fatalf("write partial calculation: %v", err)
	}
	runDocker(t, "kill", "--signal=TERM", id)
	deadline := time.Now().Add(5 * time.Second)
	for !strings.Contains(runDocker(t, "logs", id), "shutting down the server") {
		if time.Now().After(deadline) {
			t.Fatal("container did not log shutdown after SIGTERM")
		}
		time.Sleep(50 * time.Millisecond)
	}
	if _, err := io.WriteString(conn, body[len(body)-1:]); err != nil {
		t.Fatalf("finish calculation after SIGTERM: %v", err)
	}

	resp, err := http.ReadResponse(reader, nil)
	if err != nil {
		t.Fatalf("read calculation response after SIGTERM: %v", err)
	}
	data, err := io.ReadAll(resp.Body)
	if closeErr := resp.Body.Close(); closeErr != nil {
		t.Errorf("close calculation response: %v", closeErr)
	}
	if err != nil {
		t.Fatalf("read calculation body after SIGTERM: %v", err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Errorf("POST /tax/calculations after SIGTERM = %s, want 200 OK", resp.Status)
	}
	var result map[string]any
	if err := json.Unmarshal(data, &result); err != nil {
		t.Errorf("decode calculation after SIGTERM: %v", err)
	} else if result["tax"] != 0.0 || result["taxRefund"] != 123.0 {
		t.Errorf("POST /tax/calculations %s after SIGTERM = %s, want tax 0 and refund 123", body, data)
	}
	if status := runDocker(t, "wait", id); status != "0" {
		t.Errorf("docker wait after SIGTERM = %q, want 0", status)
	}
}

func waitReady(t *testing.T, addr string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+addr+"/readyz", nil)
	if err != nil {
		t.Fatalf("create readiness request: %v", err)
	}
	transport := &http.Transport{DisableKeepAlives: true, ResponseHeaderTimeout: time.Second}
	for {
		resp, err := transport.RoundTrip(req)
		if err == nil {
			if err := resp.Body.Close(); err != nil {
				t.Fatalf("close readiness response: %v", err)
			}
			if resp.StatusCode == http.StatusOK {
				return
			}
			err = fmt.Errorf("status %s", resp.Status)
		}
		if ctx.Err() != nil {
			t.Fatalf("GET /readyz did not return 200: %v", err)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func runDocker(t *testing.T, args ...string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "docker", args...).CombinedOutput()
	if err != nil {
		t.Fatalf("docker %s: %v: %s", args[0], err, out)
	}
	return strings.TrimSpace(string(out))
}
