// Demo of khqr-api: go run ./example, then open http://127.0.0.1:8112
package main

import (
	"context"
	"database/sql"
	_ "embed"
	"html/template"
	"log"
	"net/http"

	khqrapi "github.com/SORNISITH/khqr-api"
	themeui "github.com/SORNISITH/theme-ui"
	"github.com/gin-gonic/gin"
	_ "modernc.org/sqlite"
)

//go:embed index.html
var pageText string

var page = template.Must(template.New("page").Parse(pageText))

// check [Private]: stops the demo on a setup error.
func check(err error) {
	if err != nil {
		log.Fatal(err)
	}
}

func main() {
	db, err := sql.Open("sqlite", ":memory:")
	check(err)
	db.SetMaxOpenConns(1)
	r := gin.New()
	check(themeui.New(themeui.Config{Router: r, Pick: func(c *gin.Context) themeui.Theme {
		name, _ := c.Cookie("theme")
		theme, _ := themeui.Find(name)
		return theme
	}}).Init())

	khqr := khqrapi.New(khqrapi.Config{
		Router: r, DB: db, Dialect: "sqlite",
		Account: "demo_shop@aclb", Name: "Demo Shop", City: "Phnom Penh",
		Admin: func(*gin.Context) {},
	})
	check(khqr.Init())
	p, err := khqr.Create(context.Background(), khqrapi.Order{
		Ref: "order:101", Title: "Tea Order #101", Amount: 650, Currency: "USD", Back: "/",
	})
	check(err)

	r.GET("/", func(c *gin.Context) {
		if name, set := c.GetQuery("theme"); set {
			if theme, ok := themeui.Find(name); ok {
				c.SetCookie("theme", theme.Name, 0, "/", "", false, true)
			} else {
				c.SetCookie("theme", "", -1, "/", "", false, true)
			}
			c.Redirect(http.StatusSeeOther, "/")
			return
		}
		name, _ := c.Cookie("theme")
		theme, _ := themeui.Find(name)
		c.Header("Content-Type", "text/html; charset=utf-8")
		if err := page.Execute(c.Writer, gin.H{"Themes": themeui.Themes, "Theme": theme, "ID": p.ID}); err != nil {
			log.Print(err)
		}
	})
	check(r.Run("127.0.0.1:8112"))
}
