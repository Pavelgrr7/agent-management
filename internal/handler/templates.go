package handler

import (
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"

	"claude-mgmt/internal/apperr"
	"claude-mgmt/internal/model"
	"claude-mgmt/internal/service"
)

// listTemplates godoc
// @Summary      Список шаблонов промптов
// @Tags         templates
// @Produce      json
// @Security     BearerAuth
// @Success      200  {array}   model.Template
// @Failure      401  {object}  model.ErrorResponse
// @Router       /api/templates [get]
func (h *Handler) listTemplates(c *gin.Context) {
	items, err := h.Templates.List(c.Request.Context())
	if err != nil {
		h.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, items)
}

// createTemplate godoc
// @Summary      Создать шаблон
// @Tags         templates
// @Accept       json
// @Produce      json
// @Security     BearerAuth
// @Param        body  body      model.TemplateInput  true  "title: 2..100 символов, body: 1..10000"
// @Success      201   {object}  model.Template
// @Failure      400   {object}  model.ErrorResponse
// @Failure      401   {object}  model.ErrorResponse
// @Router       /api/templates [post]
func (h *Handler) createTemplate(c *gin.Context) {
	var in model.TemplateInput
	if err := decodeJSON(c, &in); err != nil {
		h.fail(c, err)
		return
	}
	t, err := h.Templates.Create(c.Request.Context(), in)
	if err != nil {
		h.fail(c, err)
		return
	}
	c.Header("Location", "/api/templates/"+strconv.FormatInt(t.ID, 10))
	c.JSON(http.StatusCreated, t)
}

// updateTemplate godoc
// @Summary      Изменить шаблон
// @Tags         templates
// @Accept       json
// @Produce      json
// @Security     BearerAuth
// @Param        id    path      int                  true  "ID шаблона"
// @Param        body  body      model.TemplateInput  true  "Новые title и body"
// @Success      200   {object}  model.Template
// @Failure      400   {object}  model.ErrorResponse
// @Failure      401   {object}  model.ErrorResponse
// @Failure      404   {object}  model.ErrorResponse
// @Router       /api/templates/{id} [put]
func (h *Handler) updateTemplate(c *gin.Context) {
	id, err := parseID(c)
	if err != nil {
		h.fail(c, err)
		return
	}
	var in model.TemplateInput
	if err := decodeJSON(c, &in); err != nil {
		h.fail(c, err)
		return
	}
	t, err := h.Templates.Update(c.Request.Context(), id, in)
	if err != nil {
		h.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, t)
}

// deleteTemplate godoc
// @Summary      Удалить шаблон
// @Tags         templates
// @Security     BearerAuth
// @Param        id   path  int  true  "ID шаблона"
// @Success      204  "Удалён"
// @Failure      400  {object}  model.ErrorResponse
// @Failure      401  {object}  model.ErrorResponse
// @Failure      404  {object}  model.ErrorResponse
// @Router       /api/templates/{id} [delete]
func (h *Handler) deleteTemplate(c *gin.Context) {
	id, err := parseID(c)
	if err != nil {
		h.fail(c, err)
		return
	}
	if err := h.Templates.Delete(c.Request.Context(), id); err != nil {
		h.fail(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

// listAudit godoc
// @Summary      Журнал аудита
// @Description  Последние отправленные промпты, нажатые клавиши и скачанные файлы (новые сверху).
// @Tags         audit
// @Produce      json
// @Security     BearerAuth
// @Param        limit  query     int  false  "Сколько записей (1..500)"  default(50)
// @Success      200    {array}   model.AuditEntry
// @Failure      400    {object}  model.ErrorResponse
// @Failure      401    {object}  model.ErrorResponse
// @Router       /api/audit [get]
func (h *Handler) listAudit(c *gin.Context) {
	limit := service.AuditLimitDefault
	if raw, ok := c.GetQuery("limit"); ok {
		n, err := strconv.Atoi(raw)
		if err != nil {
			h.fail(c, apperr.Validation("Параметр limit должен быть целым числом от 1 до 500"))
			return
		}
		limit = n
	}
	items, err := h.Audit.List(c.Request.Context(), limit)
	if err != nil {
		h.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, items)
}

// parseID разбирает :id из URL. «abc», «0», «-5» дают 400.
func parseID(c *gin.Context) (int64, error) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		return 0, apperr.Validation("Параметр id должен быть положительным целым числом")
	}
	return id, nil
}
