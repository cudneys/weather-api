package handlers

import (
	"context"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
)

// Healthz godoc
//
//	@Summary		Liveness probe
//	@Description	Returns 200 as long as the process is running. Does not touch the database.
//	@Tags			health
//	@Produce		json
//	@Success		200	{object}	map[string]string
//	@Router			/healthz [get]
func (h *Handler) Healthz(c *gin.Context) {
	c.JSON(http.StatusOK, gin.H{"status": "ok"})
}

// Readyz godoc
//
//	@Summary		Readiness probe
//	@Description	Returns 200 only when the database is reachable, otherwise 503.
//	@Tags			health
//	@Produce		json
//	@Success		200	{object}	map[string]string
//	@Failure		503	{object}	models.ErrorResponse
//	@Router			/readyz [get]
func (h *Handler) Readyz(c *gin.Context) {
	ctx, cancel := context.WithTimeout(c.Request.Context(), 3*time.Second)
	defer cancel()
	if err := h.pool.Ping(ctx); err != nil {
		fail(c, http.StatusServiceUnavailable, "not ready", "database is unreachable")
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": "ready"})
}
