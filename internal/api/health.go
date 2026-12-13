package api

import (
	"net/http"

	"github.com/gin-gonic/gin"
)

func live(c *gin.Context) {
	if applyPreconditions(c) {
		c.Status(http.StatusOK)
	}
}

func (s server) ready(c *gin.Context) {
	if _, err := s.deductions.Load(c.Request.Context()); err != nil {
		problem(c, http.StatusServiceUnavailable)
		return
	}
	live(c)
}
