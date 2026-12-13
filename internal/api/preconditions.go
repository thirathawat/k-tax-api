package api

import (
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
)

// applyPreconditions handles existing resources with no ETag or modification
// date. Only the wildcard can match. Call after normal request checks and
// before making any changes (RFC 9110 §13.2).
func applyPreconditions(c *gin.Context) bool {
	r := c.Request
	ifMatch := r.Header.Values("If-Match")
	match, matchOK := wildcard(ifMatch)
	noneMatch, noneMatchOK := wildcard(r.Header.Values("If-None-Match"))
	if !matchOK || !noneMatchOK {
		problem(c, http.StatusBadRequest)
		return false
	}
	if len(ifMatch) > 0 && !match {
		problem(c, http.StatusPreconditionFailed)
		return false
	}
	if !noneMatch {
		return true
	}
	if r.Method == http.MethodGet || r.Method == http.MethodHead {
		c.AbortWithStatus(http.StatusNotModified)
	} else {
		problem(c, http.StatusPreconditionFailed)
	}
	return false
}

// A wildcard must appear alone. Asterisks inside opaque tags are data.
func wildcard(values []string) (match, ok bool) {
	if len(values) == 1 && strings.Trim(values[0], " \t") == "*" {
		return true, true
	}
	for _, value := range values {
		quoted := false
		for _, ch := range value {
			switch ch {
			case '"':
				quoted = !quoted
			case '*':
				if !quoted {
					return false, false
				}
			}
		}
	}
	return false, true
}
