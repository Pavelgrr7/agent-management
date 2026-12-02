package handler

import (
	"mime"
	"net/http"
	"net/url"

	"github.com/gin-gonic/gin"

	"claude-mgmt/internal/apperr"
	"claude-mgmt/internal/model"
)

// listFiles godoc
// @Summary      Содержимое папки
// @Description  Файлы и папки внутри рабочей директории. dir указывается относительно неё; пусто означает корень.
// @Tags         files
// @Produce      json
// @Security     BearerAuth
// @Param        dir  query     string  false  "Папка относительно рабочей директории"
// @Success      200  {object}  model.DirListing
// @Failure      400  {object}  model.ErrorResponse
// @Failure      401  {object}  model.ErrorResponse
// @Failure      403  {object}  model.ErrorResponse  "Path Traversal"
// @Failure      404  {object}  model.ErrorResponse
// @Router       /api/files [get]
func (h *Handler) listFiles(c *gin.Context) {
	listing, err := h.Files.List(c.Request.Context(), c.Query("dir"))
	if err != nil {
		h.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, listing)
}

// fileChanges godoc
// @Summary      Изменённые файлы (git status)
// @Tags         files
// @Produce      json
// @Security     BearerAuth
// @Param        dir  query     string  false  "Папка проекта относительно рабочей директории"
// @Success      200  {object}  model.GitChanges
// @Failure      400  {object}  model.ErrorResponse  "Папка не является git-репозиторием"
// @Failure      401  {object}  model.ErrorResponse
// @Failure      403  {object}  model.ErrorResponse
// @Failure      404  {object}  model.ErrorResponse
// @Failure      503  {object}  model.ErrorResponse
// @Router       /api/files/changes [get]
func (h *Handler) fileChanges(c *gin.Context) {
	changes, err := h.Files.Changes(c.Request.Context(), c.Query("dir"))
	if err != nil {
		h.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, changes)
}

// downloadLink godoc
// @Summary      Одноразовая ссылка на скачивание
// @Description  Возвращает URL с тикетом: он действует одно скачивание и не дольше DOWNLOAD_TICKET_TTL (60 с). Нужен браузеру, который не умеет передавать Bearer в обычной ссылке.
// @Tags         files
// @Accept       json
// @Produce      json
// @Security     BearerAuth
// @Param        body  body      model.DownloadLinkRequest  true  "Путь к файлу"
// @Success      200   {object}  model.DownloadLink
// @Failure      400   {object}  model.ErrorResponse
// @Failure      401   {object}  model.ErrorResponse
// @Failure      403   {object}  model.ErrorResponse
// @Failure      404   {object}  model.ErrorResponse
// @Router       /api/files/download-link [post]
func (h *Handler) downloadLink(c *gin.Context) {
	var req model.DownloadLinkRequest
	if err := decodeJSON(c, &req); err != nil {
		h.fail(c, err)
		return
	}
	path, err := h.Files.CheckFile(req.Path)
	if err != nil {
		h.fail(c, err)
		return
	}
	ticket, expires, err := h.Tickets.Issue(path)
	if err != nil {
		h.fail(c, err)
		return
	}
	q := url.Values{"path": {path}, "ticket": {ticket}}
	c.JSON(http.StatusOK, model.DownloadLink{URL: "/api/files/download?" + q.Encode(), ExpiresAt: expires})
}

// download godoc
// @Summary      Скачать файл
// @Description  Отдаёт файл как вложение (Content-Disposition: attachment) и пишет DOWNLOAD_FILE в аудит. Авторизация: заголовок Bearer ИЛИ параметр ticket из /api/files/download-link.
// @Tags         files
// @Produce      octet-stream
// @Security     BearerAuth
// @Param        path    query     string  true   "Путь к файлу относительно рабочей директории"
// @Param        ticket  query     string  false  "Одноразовый тикет (вместо заголовка Authorization)"
// @Success      200     {file}    file
// @Failure      400     {object}  model.ErrorResponse
// @Failure      401     {object}  model.ErrorResponse
// @Failure      403     {object}  model.ErrorResponse  "Path Traversal"
// @Failure      404     {object}  model.ErrorResponse
// @Router       /api/files/download [get]
func (h *Handler) download(c *gin.Context) {
	path := c.Query("path")

	switch header, ticket := c.GetHeader("Authorization"), c.Query("ticket"); {
	case header != "":
		token, ok := bearerToken(header)
		if !ok {
			h.fail(c, apperr.Unauthorized("unauthorized", "Ожидается заголовок Authorization: Bearer <token>"))
			return
		}
		user, err := h.Auth.ParseAccessToken(token)
		if err != nil {
			h.fail(c, err)
			return
		}
		c.Set(ctxUserKey, user)
	case ticket != "":
		normalized, err := h.Files.CheckFile(path)
		if err != nil {
			h.fail(c, err)
			return
		}
		if err := h.Tickets.Consume(ticket, normalized); err != nil {
			h.fail(c, err)
			return
		}
	default:
		h.fail(c, apperr.Unauthorized("unauthorized", "Требуется заголовок Authorization: Bearer <token> или параметр ticket"))
		return
	}

	f, info, err := h.Files.OpenForDownload(c.Request.Context(), path)
	if err != nil {
		h.fail(c, err)
		return
	}
	defer f.Close()

	// application/octet-stream + attachment: браузер обязательно
	// скачает файл, а не откроет его. Иначе HTML-файл из рабочей папки
	// открылся бы на домене и смог бы прочитать токен из localStorage.
	disposition := mime.FormatMediaType("attachment", map[string]string{"filename": info.Name()})
	if disposition == "" {
		disposition = "attachment"
	}
	c.Header("Content-Type", "application/octet-stream")
	c.Header("Content-Disposition", disposition)
	c.Header("Cache-Control", "no-store")
	// ServeContent сам выставит Content-Length и поддерживает Range
	// (докачку), что полезно на мобильном интернете.
	http.ServeContent(c.Writer, c.Request, info.Name(), info.ModTime(), f)
}
