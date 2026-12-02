package handler

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"

	"claude-mgmt/internal/apperr"
	"claude-mgmt/internal/model"
)

// health godoc
// @Summary      Проверка работоспособности
// @Description  Публичный эндпоинт: жив ли сервис и доступна ли база.
// @Tags         system
// @Produce      json
// @Success      200  {object}  model.HealthResponse
// @Failure      503  {object}  model.HealthResponse
// @Router       /api/health [get]
func (h *Handler) health(c *gin.Context) {
	ctx, cancel := context.WithTimeout(c.Request.Context(), 2*time.Second)
	defer cancel()

	resp := model.HealthResponse{Status: "ok", Service: "agent-bridge", Database: "ok"}
	if err := h.DB.Ping(ctx); err != nil {
		h.Log.Warn("health: database ping failed", "err", err)
		resp.Status, resp.Database = "degraded", "unavailable"
		c.JSON(http.StatusServiceUnavailable, resp)
		return
	}
	c.JSON(http.StatusOK, resp)
}

// login godoc
// @Summary      Вход
// @Description  Сверяет пароль с bcrypt-хешем из PostgreSQL и выдаёт JWT. Не больше 5 попыток в минуту с одного IP.
// @Tags         auth
// @Accept       json
// @Produce      json
// @Param        body  body      model.LoginRequest  true  "Логин и пароль"
// @Success      200   {object}  model.LoginResponse
// @Failure      400   {object}  model.ErrorResponse
// @Failure      401   {object}  model.ErrorResponse
// @Failure      429   {object}  model.ErrorResponse
// @Router       /api/auth/login [post]
func (h *Handler) login(c *gin.Context) {
	var req model.LoginRequest
	if err := decodeJSON(c, &req); err != nil {
		h.fail(c, err)
		return
	}
	if err := req.Validate(); err != nil {
		h.fail(c, err)
		return
	}

	resp, err := h.Auth.Login(c.Request.Context(), req.Username, req.Password)
	if err != nil {
		if ae := (*apperr.Error)(nil); errors.As(err, &ae) && ae.Kind == apperr.KindUnauthorized {
			h.Log.Warn("login failed", "username", req.Username, "ip", c.ClientIP())
		}
		h.fail(c, err)
		return
	}
	h.Log.Info("login succeeded", "username", req.Username, "ip", c.ClientIP())
	c.JSON(http.StatusOK, resp)
}
