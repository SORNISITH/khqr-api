package khqrapi

import (
	"bytes"
	"embed"
	"errors"
	"fmt"
	"html/template"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"rsc.io/qr"
)

//go:embed web
var web embed.FS

var pageTemplate = template.Must(template.ParseFS(web, "web/page.html"))

// base [Private]: returns the address of the pages.
func (m *Module) base() string {
	if group, ok := m.config.Router.(interface{ BasePath() string }); ok {
		return strings.TrimRight(group.BasePath(), "/") + m.config.Prefix
	}
	return m.config.Prefix
}

// mount [Private]: mounts the pages.
func (m *Module) mount() error {
	r := m.config.Router.Group(m.config.Prefix)
	for name, kind := range map[string]string{"khqr.css": "text/css; charset=utf-8", "khqr.js": "text/javascript; charset=utf-8"} {
		data, err := web.ReadFile("web/" + name)
		if err != nil {
			return fmt.Errorf("khqr-api: %w", err)
		}
		r.GET("/web/"+name, func(c *gin.Context) {
			c.Header("Cache-Control", "no-cache")
			c.Header("X-Content-Type-Options", "nosniff")
			c.Data(http.StatusOK, kind, data)
		})
	}
	r.GET("/:id", m.handlePage)
	r.GET("/:id/code.png", m.handleImage)
	r.GET("/:id/status", m.handleStatus)
	r.GET("/:id/bank", m.handleBank)
	r.POST("/:id/claim", m.handleClaim)
	if m.config.Admin != nil {
		r.GET("/admin", m.config.Admin, m.handleAdmin)
		r.GET("/admin/payments", m.config.Admin, m.handlePayments)
		r.POST("/admin/payments/:id", m.config.Admin, m.handlePaid)
		r.DELETE("/admin/payments/:id", m.config.Admin, m.handleDelete)
	}
	return nil
}

// fail [Private]: answers 404 or 500.
func (m *Module) fail(c *gin.Context, err error) {
	if errors.Is(err, ErrNotFound) {
		c.JSON(http.StatusNotFound, gin.H{"error": "payment not found"})
		return
	}
	m.config.Logger.Error("khqr-api: "+c.Request.Method+" "+c.FullPath(), "error", err)
	c.JSON(http.StatusInternalServerError, gin.H{"error": "something went wrong, try again"})
}

// page [Private]: writes the page of a payment, or the list of the shop.
func (m *Module) page(c *gin.Context, p *Payment) {
	name := m.receiver.name
	if p != nil {
		if fields, err := split(p.Code); err == nil {
			name = fields["59"]
		}
	}
	settings := gin.H{"base": m.base(), "lang": m.config.Lang, "texts": m.config.Texts, "byHand": m.config.Token == ""}
	if p != nil {
		settings["payment"], settings["code"] = m.view(*p), p.Code
	}
	var page bytes.Buffer
	if err := pageTemplate.Execute(&page, gin.H{"Lang": m.config.Lang, "CSS": template.CSS(m.config.CSS), "Base": m.base(), "Payment": p, "Name": name, "Settings": settings}); err != nil {
		m.fail(c, err)
		return
	}
	c.Header("Cache-Control", "no-store")
	c.Header("Referrer-Policy", "no-referrer")
	c.Data(http.StatusOK, "text/html; charset=utf-8", page.Bytes())
}

// view [Private]: what the customer can see.
func (m *Module) view(p Payment) gin.H {
	return gin.H{"id": p.ID, "status": p.Status, "amount": p.Amount, "currency": p.Currency, "expires_at": p.ExpiresAt, "expired": p.ExpiresAt < time.Now().UnixMilli(),
		"searching": p.Status == Claimed && m.config.Token != "" && p.Checks < maxChecks}
}

// handlePage [Route]: GET /khqr/:id
func (m *Module) handlePage(c *gin.Context) {
	p, err := m.Payment(c.Request.Context(), c.Param("id"))
	if err == nil && !p.Seen {
		_, err = m.table.Exec(c.Request.Context(), "UPDATE {t} SET seen = ? WHERE id = ?", true, p.ID)
	}
	if err != nil {
		m.fail(c, err)
		return
	}
	m.page(c, &p)
}

// handleImage [Route]: GET /khqr/:id/code.png
func (m *Module) handleImage(c *gin.Context) {
	p, err := m.Payment(c.Request.Context(), c.Param("id"))
	if err != nil {
		m.fail(c, err)
		return
	}
	code, err := qr.Encode(p.Code, qr.M)
	if err != nil {
		m.fail(c, err)
		return
	}
	c.Header("Cache-Control", "private, max-age=3600")
	c.Data(http.StatusOK, "image/png", code.PNG())
}

// handleBank [Route]: GET /khqr/:id/bank, {"url": ""} when Bakong gives no link
func (m *Module) handleBank(c *gin.Context) {
	p, err := m.Payment(c.Request.Context(), c.Param("id"))
	if err != nil {
		m.fail(c, err)
		return
	}
	link := ""
	if p.Status == Open && p.ExpiresAt > time.Now().UnixMilli() {
		if link, err = m.bankLink(c.Request.Context(), p); err != nil {
			m.config.Logger.Warn("khqr-api: link to the Bakong app", "error", err)
		}
	}
	c.Header("Cache-Control", "private, max-age=600")
	c.JSON(http.StatusOK, gin.H{"url": link})
}

// handleStatus [Route]: GET /khqr/:id/status
func (m *Module) handleStatus(c *gin.Context) {
	p, err := m.check(c.Request.Context(), c.Param("id"))
	m.answer(c, p, err)
}

// handleClaim [Route]: POST /khqr/:id/claim
func (m *Module) handleClaim(c *gin.Context) {
	p, err := m.Claim(c.Request.Context(), c.Param("id"))
	m.answer(c, p, err)
}

// answer [Private]: writes the state for the customer.
func (m *Module) answer(c *gin.Context, p Payment, err error) {
	if err != nil {
		m.fail(c, err)
		return
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, m.view(p))
}

// handleAdmin [Route]: GET /khqr/admin
func (m *Module) handleAdmin(c *gin.Context) { m.page(c, nil) }

// handlePayments [Route]: GET /khqr/admin/payments?status=claimed&page=1
func (m *Module) handlePayments(c *gin.Context) {
	page, _ := strconv.Atoi(c.Query("page"))
	all, err := m.Payments(c.Request.Context(), c.Query("status"), page)
	if err != nil {
		m.fail(c, err)
		return
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, all)
}

// handlePaid [Route]: POST /khqr/admin/payments/:id
func (m *Module) handlePaid(c *gin.Context) {
	p, err := m.MarkPaid(c.Request.Context(), c.Param("id"), "")
	if err != nil {
		m.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, p)
}

// handleDelete [Route]: DELETE /khqr/admin/payments/:id
func (m *Module) handleDelete(c *gin.Context) {
	if err := m.Delete(c.Request.Context(), c.Param("id")); err != nil {
		m.fail(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}
