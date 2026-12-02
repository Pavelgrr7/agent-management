package handler

import (
	"fmt"
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"

	"claude-mgmt/internal/apperr"
	"claude-mgmt/internal/model"
	"claude-mgmt/internal/service"
)

// listSessions godoc
// @Summary      Список tmux-сессий
// @Tags         sessions
// @Produce      json
// @Security     BearerAuth
// @Success      200  {array}   model.Session
// @Failure      401  {object}  model.ErrorResponse
// @Failure      503  {object}  model.ErrorResponse  "tmux недоступен"
// @Router       /api/sessions [get]
func (h *Handler) listSessions(c *gin.Context) {
	sessions, err := h.Sessions.List(c.Request.Context())
	if err != nil {
		h.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, sessions)
}

// sessionScreen godoc
// @Summary      Экран сессии
// @Description  Последние N строк активной панели с ANSI-цветами (tmux capture-pane -e -p).
// @Tags         sessions
// @Produce      json
// @Security     BearerAuth
// @Param        name   path      string  true   "Имя сессии (^[a-zA-Z0-9_-]{1,64}$)"
// @Param        lines  query     int     false  "Сколько строк вернуть (1..2000)"  default(150)
// @Success      200    {object}  model.Screen
// @Failure      400    {object}  model.ErrorResponse
// @Failure      401    {object}  model.ErrorResponse
// @Failure      404    {object}  model.ErrorResponse
// @Failure      503    {object}  model.ErrorResponse
// @Router       /api/sessions/{name}/screen [get]
func (h *Handler) sessionScreen(c *gin.Context) {
	lines := service.ScreenLinesDefault
	if raw, ok := c.GetQuery("lines"); ok {
		n, err := strconv.Atoi(raw)
		if err != nil {
			h.fail(c, apperr.Validation(fmt.Sprintf("Параметр lines должен быть целым числом от 1 до %d", service.ScreenLinesMax)))
			return
		}
		lines = n
	}

	screen, err := h.Sessions.Capture(c.Request.Context(), c.Param("name"), lines)
	if err != nil {
		h.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, screen)
}

// sendPrompt godoc
// @Summary      Отправить промпт
// @Description  Вводит текст в сессию (tmux send-keys -l), нажимает Enter и пишет запись SEND_PROMPT в аудит.
// @Tags         sessions
// @Accept       json
// @Produce      json
// @Security     BearerAuth
// @Param        name  path      string                   true  "Имя сессии"
// @Param        body  body      model.SendPromptRequest  true  "Текст промпта (до 10 000 символов)"
// @Success      200   {object}  model.StatusResponse
// @Failure      400   {object}  model.ErrorResponse
// @Failure      401   {object}  model.ErrorResponse
// @Failure      404   {object}  model.ErrorResponse
// @Failure      503   {object}  model.ErrorResponse
// @Router       /api/sessions/{name}/send [post]
func (h *Handler) sendPrompt(c *gin.Context) {
	var req model.SendPromptRequest
	if err := decodeJSON(c, &req); err != nil {
		h.fail(c, err)
		return
	}
	req.Normalize()
	if err := req.Validate(); err != nil {
		h.fail(c, err)
		return
	}
	if err := h.Sessions.SendText(c.Request.Context(), c.Param("name"), req.Text); err != nil {
		h.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, model.StatusResponse{Status: "sent"})
}

// sendKey godoc
// @Summary      Нажать спецклавишу
// @Description  Только из белого списка: Enter, Escape, C-c, Up, Down, Left, Right, Tab, y, n, 1, 2, 3.
// @Tags         sessions
// @Accept       json
// @Produce      json
// @Security     BearerAuth
// @Param        name  path      string                true  "Имя сессии"
// @Param        body  body      model.SendKeyRequest  true  "Клавиша"
// @Success      200   {object}  model.StatusResponse
// @Failure      400   {object}  model.ErrorResponse
// @Failure      401   {object}  model.ErrorResponse
// @Failure      404   {object}  model.ErrorResponse
// @Failure      503   {object}  model.ErrorResponse
// @Router       /api/sessions/{name}/keys [post]
func (h *Handler) sendKey(c *gin.Context) {
	var req model.SendKeyRequest
	if err := decodeJSON(c, &req); err != nil {
		h.fail(c, err)
		return
	}
	if err := h.Sessions.SendKey(c.Request.Context(), c.Param("name"), req.Key); err != nil {
		h.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, model.StatusResponse{Status: "sent"})
}
