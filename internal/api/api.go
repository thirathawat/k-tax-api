// Package api serves the K-Tax HTTP endpoints.
package api

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"mime"
	"net"
	"net/http"
	"strings"
	"syscall"

	"github.com/gin-gonic/gin"
	jsonv2 "github.com/go-json-experiment/json"
	"github.com/thirathawat/k-tax-api/internal/tax"
)

// Deductions provides a shared policy snapshot and independent field updates.
type Deductions interface {
	Load(context.Context) (tax.Deductions, error)
	SetPersonal(context.Context, tax.Amount) error
	SetKReceipt(context.Context, tax.Amount) error
}

type server struct {
	deductions Deductions
}

// New builds the K-Tax router with request limits and authenticated admin routes.
func New(deductions Deductions, admin Credentials) http.Handler {
	s := server{deductions: deductions}
	router := gin.New()
	router.RedirectTrailingSlash = false
	router.HandleMethodNotAllowed = true
	router.ForwardedByClientIP = false
	router.Use(handleFailures, gin.CustomRecoveryWithWriter(nil, recoverRequest), requestPolicy)
	router.NoRoute(func(c *gin.Context) { problem(c, http.StatusNotFound) })
	router.NoMethod(func(c *gin.Context) { problem(c, http.StatusMethodNotAllowed) })

	router.GET("/livez", live)
	router.HEAD("/livez", live)
	router.GET("/readyz", s.ready)
	router.HEAD("/readyz", s.ready)
	router.POST("/tax/calculations", s.calculate)
	router.POST("/tax/calculations/upload-csv", s.calculateCSV)

	settings := router.Group("/admin/deductions", admin.authenticate)
	settings.POST("/personal", s.setPersonal)
	settings.POST("/k-receipt", s.setKReceipt)

	// Apply the limit before Gin wraps the writer so net/http can stop
	// draining an oversized body and send the error immediately.
	const maxBody = 1 << 20
	return http.MaxBytesHandler(router, maxBody)
}

func handleFailures(c *gin.Context) {
	c.Next()

	status := c.Writer.Status()
	if err := c.Errors.Last(); err != nil {
		// Gin records connection aborts but would still send its default 200.
		// Let net/http end the request without writing or dumping the panic.
		if errors.Is(err, http.ErrAbortHandler) || errors.Is(err, syscall.EPIPE) || errors.Is(err, syscall.ECONNRESET) {
			panic(http.ErrAbortHandler)
		}
		if c.Writer.Size() > 0 {
			abortResponse(c)
		}
		slog.Error("failed to write HTTP response", "route", c.FullPath(), "status", status)
	} else if status >= http.StatusInternalServerError {
		slog.Error("HTTP request failed", "route", c.FullPath(), "status", status)
	}
}

func recoverRequest(c *gin.Context, _ any) {
	if c.Writer.Written() {
		abortResponse(c)
	}
	// Gin is already unwinding here. Keep a second writer panic out of
	// net/http's panic log, which includes the raw panic value.
	defer func() {
		if recover() != nil {
			abortResponse(c)
		}
	}()
	problem(c, http.StatusInternalServerError)
}

func abortResponse(c *gin.Context) {
	slog.Error("failed to write HTTP response", "route", c.FullPath(), "status", c.Writer.Status())
	panic(http.ErrAbortHandler)
}

func requestPolicy(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	// Gin matches decoded paths. A percent-encoded slash is data inside a
	// segment, not a delimiter between the static routes registered here.
	raw := c.Request.URL.RawPath
	if strings.Contains(raw, "%2F") || strings.Contains(raw, "%2f") {
		c.Header("Allow", "")
		problem(c, http.StatusNotFound)
	}
}

func readJSON(c *gin.Context, dst any) bool {
	body, _, ok := readPOST(c, gin.MIMEJSON)
	if !ok {
		return false
	}
	// The strict decoder rejects duplicate keys and preserves decimal amounts.
	if jsonv2.Unmarshal(body, dst, jsonv2.RejectUnknownMembers(true), jsonv2.WithUnmarshalers(amountDecoder)) != nil {
		problem(c, http.StatusBadRequest)
		return false
	}
	return true
}

func readPOST(c *gin.Context, mediaType string) ([]byte, map[string]string, bool) {
	if len(c.Request.Header.Values("Content-Type")) > 1 {
		problem(c, http.StatusBadRequest)
		return nil, nil, false
	}
	media, params, err := mime.ParseMediaType(c.GetHeader("Content-Type"))
	if err != nil || media != mediaType {
		c.Header("Accept", mediaType)
		problem(c, http.StatusUnsupportedMediaType)
		return nil, nil, false
	}
	if !identityEncoding(c.Request.Header.Values("Content-Encoding")) {
		c.Header("Accept-Encoding", "identity")
		problem(c, http.StatusUnsupportedMediaType)
		return nil, nil, false
	}

	body, err := io.ReadAll(c.Request.Body)
	if err != nil {
		problem(c, bodyErrorStatus(err))
		return nil, nil, false
	}
	return body, params, true
}

func identityEncoding(values []string) bool {
	for _, value := range values {
		for token := range strings.SplitSeq(value, ",") {
			coding := strings.Trim(token, " \t")
			if coding != "" && !strings.EqualFold(coding, "identity") {
				return false
			}
		}
	}
	return true
}

func bodyErrorStatus(err error) int {
	var tooLarge *http.MaxBytesError
	var networkError net.Error
	switch {
	case errors.As(err, &tooLarge):
		return http.StatusRequestEntityTooLarge
	case errors.As(err, &networkError) && networkError.Timeout():
		return http.StatusRequestTimeout
	default:
		return http.StatusBadRequest
	}
}

type problemResponse struct {
	Status int    `json:"status"`
	Title  string `json:"title"`
}

func problem(c *gin.Context, status int) {
	title := http.StatusText(status)
	if status == http.StatusRequestEntityTooLarge {
		// Go retains the older phrase for 413. Use RFC 9110's title.
		title = "Content Too Large"
	}
	c.Header("Content-Type", "application/problem+json")
	c.AbortWithStatusJSON(status, problemResponse{Status: status, Title: title})
}

func writeJSON(c *gin.Context, value any) {
	c.Header("Content-Type", gin.MIMEJSON)
	c.JSON(http.StatusOK, value)
}
