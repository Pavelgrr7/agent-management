// Package web вшивает фронтенд (index.html, app.js, app.css) прямо в бинарник
// через go:embed и раздаёт его на "/". Отдельной сборки фронта нет.
//
// JS и CSS вынесены из index.html в отдельные файлы, чтобы включить строгий
// Content-Security-Policy без 'unsafe-inline' для скриптов: браузер выполнит
// только /app.js и ansi_up с CDN (с проверкой SRI-хеша), и никакой
// внедрённый <script> не запустится.
package web

import (
	_ "embed"
	"net/http"

	"github.com/gin-gonic/gin"
)

//go:embed index.html
var indexHTML []byte

//go:embed app.js
var appJS []byte

//go:embed app.css
var appCSS []byte

// В script-src указан полный путь до одного файла, а не весь jsdelivr,
// так что подгрузить другой пакет с этого CDN не получится.
// style-src 'unsafe-inline' нужен ansi_up: цвета он задаёт через style="...".
const contentSecurityPolicy = "default-src 'self'; " +
	"script-src 'self' https://cdn.jsdelivr.net/npm/ansi_up@5.2.1/ansi_up.js; " +
	"style-src 'self' 'unsafe-inline'; " +
	"img-src 'self' data:; " +
	"connect-src 'self'; " +
	"object-src 'none'; base-uri 'none'; frame-ancestors 'none'; form-action 'self'"

func Register(r *gin.Engine) {
	r.GET("/", serve("text/html; charset=utf-8", indexHTML))
	r.GET("/app.js", serve("text/javascript; charset=utf-8", appJS))
	r.GET("/app.css", serve("text/css; charset=utf-8", appCSS))
}

func serve(contentType string, body []byte) gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Header("Content-Security-Policy", contentSecurityPolicy)
		c.Header("Cache-Control", "no-cache") // браузер перепроверяет файл после деплоя
		c.Data(http.StatusOK, contentType, body)
	}
}
