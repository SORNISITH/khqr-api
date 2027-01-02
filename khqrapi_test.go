package khqrapi

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"bytes"
	dbconnector "github.com/SORNISITH/db-connector"
	"github.com/gin-gonic/gin"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"image/png"
	"rsc.io/qr"
)

func call(t *testing.T, r http.Handler, method, path string, status int, into any) string {
	t.Helper()
	q := httptest.NewRequest(method, path, nil)
	if strings.Contains(path, "admin") {
		q.Header.Set("X-User", "boss")
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, q)
	if w.Code != status {
		t.Fatalf("%s %s: %d, want %d: %.300s", method, path, w.Code, status, w.Body)
	}
	if into != nil {
		if err := json.Unmarshal(w.Body.Bytes(), into); err != nil {
			t.Fatal(err, w.Body)
		}
	}
	return w.Body.String()
}

// The wanted texts come from the official package bakong-khqr 1.0.20.
func TestCode(t *testing.T) {
	now, end := time.UnixMilli(1798200000000), time.UnixMilli(1798200900000)
	mine, err := Config{Account: "sok_shop@aclb", Name: "Sok Shop", City: "Phnom Penh"}.receiver()
	if err != nil {
		t.Fatal(err)
	}
	const static = "00020101021130390013sok_shop@aclb01061234560208Dev Bank5204599953031165802KH5908Sok Shop6010Phnom Penh6304D7BF"
	bank, err := Config{QR: static}.receiver()
	if err != nil {
		t.Fatal(err)
	}
	for i, x := range []struct {
		r        receiver
		amount   int64
		currency string
		want     string
	}{
		{mine, 1250, "USD", "00020101021229170013sok_shop@aclb520459995303840540512.505802KH5908Sok Shop6010Phnom Penh62120108ABCD234599340013179820000000001131798200900000630414A3"},
		{mine, 300, "USD", "00020101021229170013sok_shop@aclb520459995303840540135802KH5908Sok Shop6010Phnom Penh62120108ABCD23459934001317982000000000113179820090000063042779"},
		{mine, 50000, "KHR", "00020101021229170013sok_shop@aclb5204599953031165405500005802KH5908Sok Shop6010Phnom Penh62120108ABCD2345993400131798200000000011317982009000006304D2B8"},
		{bank, 905, "USD", "00020101021230390013sok_shop@aclb01061234560208Dev Bank52045999530384054049.055802KH5908Sok Shop6010Phnom Penh62120108ABCD2345993400131798200000000011317982009000006304BB62"},
	} {
		if got := x.r.code(x.amount, x.currency, "ABCD2345", now, end); got != x.want {
			t.Errorf("%d:\n%s\n%s", i, got, x.want)
		}
	}
	for _, wrong := range []Config{
		{Account: "sok", Name: "Sok", City: "PP"}, {Account: "a@b@c", Name: "Sok", City: "PP"}, {Account: "a@b", City: "PP"},
		{Account: "a@b", Name: "សុខ", City: "PP"}, {QR: static[:len(static)-3]}, {QR: strings.Replace(static, "Sok", "Eve", 1)}, {QR: "hello world"}, {QR: "00-1"},
	} {
		if _, err := wrong.receiver(); err == nil {
			t.Errorf("accepted: %+v", wrong)
		}
	}
}

func boss(c *gin.Context) {
	if c.GetHeader("X-User") != "boss" {
		c.AbortWithStatus(http.StatusForbidden)
	}
}

func TestPayment(t *testing.T) {
	gin.SetMode(gin.TestMode)
	eachDatabase(t, func(t *testing.T, db *sql.DB, dialect, table string) {
		ctx := t.Context()
		var asked atomic.Int64
		answer := `{"responseCode":1,"errorCode":1,"data":null}`
		bank := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
			asked.Add(1)
			body, _ := io.ReadAll(q.Body)
			if q.URL.Path != "/v1/check_transaction_by_md5" || q.Header.Get("Authorization") != "Bearer tok" || !strings.HasPrefix(string(body), `{"md5":"`) {
				t.Error(q.URL.Path, string(body))
			}
			fmt.Fprint(w, answer)
		}))
		defer bank.Close()
		var paid, claimed []Payment
		broken := true
		r := gin.New()
		m := New(Config{Router: r.Group("/x"), DB: db, Dialect: dialect, Table: table, Account: "sok@aclb", Name: "Sok <b>", Token: "tok", API: bank.URL, Admin: boss,
			OnPaid: func(_ context.Context, p Payment) error {
				paid = append(paid, p)
				if broken {
					return errors.New("database is away")
				}
				return nil
			}, OnClaim: func(_ context.Context, p Payment) { claimed = append(claimed, p) }})
		must := func(err error) {
			t.Helper()
			if err != nil {
				t.Fatal(err)
			}
		}
		must(m.Init())
		soon := func(id string) { // no break between two questions
			_, err := m.table.Exec(ctx, "UPDATE {t} SET check_at = 0 WHERE id = ?", id)
			must(err)
		}

		for _, wrong := range []Order{{Amount: 5}, {Ref: "a"}, {Ref: "a", Amount: 5, Currency: "THB"}} {
			if _, err := m.Create(ctx, wrong); err == nil {
				t.Errorf("accepted: %+v", wrong)
			}
		}
		order := Order{Ref: "repair:1", Title: "<i>Repair", Amount: 1250, Back: "/repair"}
		link, err := m.Pay(ctx, order)
		must(err)
		again, err := m.Pay(ctx, order)
		must(err)
		if link != again || !strings.HasPrefix(link, "/x/khqr/") {
			t.Error("a new code for the same order: ", link, again)
		}
		order.Amount = 1300
		if other, _ := m.Pay(ctx, order); other == link {
			t.Error("the old code after a new price")
		}
		page := call(t, r, "GET", link, 200, nil)
		if strings.Contains(page, "<i>") || strings.Contains(page, "Sok <b>") || !strings.Contains(page, `href="/repair"`) || !strings.Contains(page, `"code":"000201`) {
			t.Error(page)
		}
		if image := call(t, r, "GET", link+"/code.png", 200, nil); !strings.HasPrefix(image, "\x89PNG") {
			t.Error("no picture")
		}
		call(t, r, "GET", "/x/khqr/none", 404, nil)

		var state struct {
			Status    string
			Searching bool
		}
		if call(t, r, "GET", link+"/status", 200, &state); state.Status != Open || asked.Load() != 0 {
			t.Error("Bakong is asked before the customer pays")
		}
		call(t, r, "POST", link+"/claim", 200, &state)
		call(t, r, "POST", link+"/claim", 200, &state)
		if call(t, r, "GET", link+"/status", 200, &state); state.Status != Claimed || !state.Searching || asked.Load() != 1 {
			t.Error("no break between two questions: ", state, asked.Load())
		}
		id := link[strings.LastIndex(link, "/")+1:]
		for _, wrong := range []string{`{"responseCode":0,"data":{"currency":"USD","amount":12.4}}`, `{"responseCode":0,"data":{"currency":"KHR","amount":12.5}}`, `<html>`, `{}`} {
			answer = wrong
			soon(id)
			if call(t, r, "GET", link+"/status", 200, &state); state.Status != Claimed {
				t.Error("paid with ", wrong)
			}
		}
		answer = `{"responseCode":0,"data":{"fromAccountId":"ann@aclb","currency":"USD","amount":"12.5"}}`
		soon(id)
		call(t, r, "GET", link+"/status", 200, &state)
		if state.Status != Paid || len(paid) != 1 || paid[0].Payer != "ann@aclb" || paid[0].Ref != "repair:1" {
			t.Fatalf("%+v %+v", state, paid)
		}
		_, err = m.MarkPaid(ctx, id, "")
		must(err)
		if again, err := m.Create(ctx, Order{Ref: "repair:1", Amount: 1250}); err != nil || again.ID != id {
			t.Error("a second code for a paid order: ", again.ID, err)
		}
		must(m.Run(ctx))
		if len(paid) != 1 {
			t.Error("OnPaid runs twice at the same time")
		}
		broken = false
		_, err = m.table.Exec(ctx, "UPDATE {t} SET paid_at = 1 WHERE id = ?", id)
		must(err)
		must(m.Run(ctx))
		must(m.Run(ctx))
		if len(paid) != 2 {
			t.Error("OnPaid after an error: ", len(paid))
		}

		// The customer pays and closes the page.
		p, err := m.Create(ctx, Order{Ref: "print:1", Amount: 50000, Currency: "KHR"})
		must(err)
		unseen, err := m.Create(ctx, Order{Ref: "print:2", Amount: 50000, Currency: "KHR"})
		must(err)
		call(t, r, "GET", "/x/khqr/"+p.ID, 200, nil)
		_, err = m.table.Exec(ctx, "UPDATE {t} SET expires_at = 1 WHERE id IN (?, ?)", p.ID, unseen.ID)
		must(err)
		before := asked.Load()
		answer = `{"responseCode":0,"data":{"fromAccountId":"bo@aclb","currency":"KHR","amount":50000}}`
		must(m.Run(ctx))
		must(m.Run(ctx))
		if p, _ = m.Payment(ctx, p.ID); p.Status != Paid || asked.Load() != before+1 {
			t.Error("late payment: ", p.Status, asked.Load()-before)
		}

		// A strange answer for one payment does not block the next one.
		late := []string{}
		for i := range 5 {
			p, err := m.Create(ctx, Order{Ref: fmt.Sprint("late:", i), Amount: 100})
			must(err)
			_, err = m.table.Exec(ctx, "UPDATE {t} SET seen = ?, expires_at = ? WHERE id = ?", true, i+1, p.ID)
			must(err)
			late = append(late, p.ID)
		}
		before, answer = asked.Load(), `{"responseCode":1,"errorCode":9,"responseMessage":"strange"}`
		if m.Run(ctx) == nil || asked.Load() != before+3 {
			t.Error("asked, want 3: ", asked.Load()-before)
		}
		answer = `{"responseCode":0,"data":{"fromAccountId":"bo@aclb","currency":"USD","amount":1}}`
		must(m.Run(ctx))
		for i, id := range late {
			if p, err := m.Payment(ctx, id); err != nil || (p.Status == Paid) != (i >= 3) {
				t.Error("late payment ", i, p.Status, err)
			}
		}

		// Another receiver for one order.
		mine := Order{Ref: "shop:1", Amount: 500, Account: "ann@aclb", Name: "Ann <b>"}
		p, err = m.Create(ctx, mine)
		must(err)
		if page := call(t, r, "GET", "/x/khqr/"+p.ID, 200, nil); !strings.Contains(p.Code, "ann@aclb") || strings.Contains(p.Code, "sok@aclb") || !strings.Contains(page, "Ann &lt;b&gt;") {
			t.Error("wrong receiver: ", p.Code)
		}
		mine.Account = "bob@aclb"
		if other, err := m.Create(ctx, mine); err != nil || other.ID == p.ID || !strings.Contains(other.Code, "bob@aclb") {
			t.Error("the old account after a change: ", err)
		}
		mine.Account = "bob"
		if _, err := m.Create(ctx, mine); err == nil || Check("ann@aclb", "Ann", "") != nil || Check("ann@aclb", "", "") == nil {
			t.Error("wrong account accepted")
		}
		_, err = m.table.Exec(ctx, "UPDATE {t} SET status = ? WHERE id = ?", Claimed, p.ID)
		must(err)
		count := len(paid)
		must(m.Confirm(ctx, "shop:1"))
		if p, _ = m.Payment(ctx, p.ID); p.Status != Paid || len(paid) != count {
			t.Error("not confirmed: ", p.Status)
		}
		_, err = m.table.Exec(ctx, "DELETE FROM {t} WHERE ref = ?", "shop:1")
		must(err)
		nobody := New(Config{DB: db, Dialect: dialect, Table: table})
		must(nobody.Init())
		if _, err := nobody.Create(ctx, Order{Ref: "a", Amount: 5}); err == nil {
			t.Error("a payment for nobody")
		}

		// Never confirmed: the shop looks.
		p, err = m.Create(ctx, Order{Ref: "print:3", Amount: 100})
		must(err)
		answer = `{"responseCode":1,"errorCode":1,"data":null}`
		call(t, r, "POST", "/x/khqr/"+p.ID+"/claim", 200, nil)
		for range maxChecks + 2 {
			soon(p.ID)
			call(t, r, "GET", "/x/khqr/"+p.ID+"/status", 200, &state)
		}
		if state.Searching || len(claimed) != 1 {
			t.Error(state, len(claimed))
		}
		if q, _ := m.Create(ctx, Order{Ref: "print:3", Amount: 100}); q.ID != p.ID {
			t.Error("a second code for a payment that is being checked")
		}
		var all []Payment
		if call(t, r, "GET", "/x/khqr/admin/payments?status=claimed", 200, &all); len(all) != 1 {
			t.Error(all)
		}
		call(t, r, "GET", "/x/khqr/admin", 200, nil)
		call(t, r, "POST", "/x/khqr/admin/payments/"+p.ID, 200, nil)
		call(t, r, "DELETE", "/x/khqr/admin/payments/"+p.ID, 404, nil)
		call(t, r, "DELETE", "/x/khqr/admin/payments/"+unseen.ID, 204, nil)
		q := httptest.NewRequest("GET", "/x/khqr/admin/payments", nil)
		w := httptest.NewRecorder()
		if r.ServeHTTP(w, q); w.Code != 403 {
			t.Error("everyone sees the payments")
		}
	})
}

func eachDatabase(t *testing.T, test func(t *testing.T, db *sql.DB, dialect, table string)) {
	for name, dsn := range map[string]string{
		"sqlite":   filepath.Join(t.TempDir(), "test.db"),
		"postgres": env("DB_TEST_POSTGRES_DSN", "postgres://nzshare:nzshare@127.0.0.1:5432/nzshare?sslmode=disable"),
		"mysql":    env("DB_TEST_MYSQL_DSN", "nzshare:nzshare@tcp(127.0.0.1:3306)/nzshare?parseTime=true"),
	} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			db, err := dbconnector.Open(ctx, dbconnector.Config{Dialect: dbconnector.Dialect(name), DSN: dsn})
			if err != nil {
				if name == "sqlite" {
					t.Fatal(err)
				}
				t.Skip("no server: ", err)
			}
			table := fmt.Sprintf("nz_test_%d", time.Now().UnixNano()%1e10)
			t.Cleanup(func() {
				if _, err := db.DB.Exec("DROP TABLE IF EXISTS " + table); err != nil {
					t.Error(err)
				}
				db.Close()
			})
			test(t, db.DB, name, table)
		})
	}
}

func env(name, fallback string) string {
	if value := os.Getenv(name); value != "" {
		return value
	}
	return fallback
}

func TestRead(t *testing.T) {
	const static = "00020101021130390013sok_shop@aclb01061234560208Dev Bank5204599953031165802KH5908Sok Shop6010Phnom Penh6304D7BF"
	// screen is a picture of a phone: the code is small and has a coloured frame.
	screen := func(text string) io.Reader {
		code, err := qr.Encode(text, qr.M)
		if err != nil {
			t.Fatal(err)
		}
		code.Scale = 5
		photo := image.NewRGBA(image.Rect(0, 0, 700, 1400))
		square, _ := png.Decode(bytes.NewReader(code.PNG()))
		draw.Draw(photo, photo.Bounds(), image.NewUniform(color.RGBA{200, 20, 30, 255}), image.Point{}, draw.Src)
		draw.Draw(photo, square.Bounds().Add(image.Pt(120, 500)), square, image.Point{}, draw.Src)
		middle := square.Bounds().Dx() / 2
		draw.Draw(photo, image.Rect(-18, -18, 18, 18).Add(image.Pt(120+middle, 500+middle)), image.NewUniform(color.RGBA{0, 60, 120, 255}), image.Point{}, draw.Src)
		var out bytes.Buffer
		if err := jpeg.Encode(&out, photo, &jpeg.Options{Quality: 70}); err != nil {
			t.Fatal(err)
		}
		return &out
	}
	if text, name, err := Read(screen(static)); err != nil || text != static || name != "Sok Shop" {
		t.Error(text, name, err)
	}
	var huge bytes.Buffer
	_ = png.Encode(&huge, image.NewGray(image.Rect(0, 0, 4000, 4000)))
	for name, wrong := range map[string]io.Reader{"link": screen("https://example.com"), "changed": screen(strings.Replace(static, "Sok", "Eve", 1)), "text": strings.NewReader("hello"), "huge": &huge} {
		if _, _, err := Read(wrong); err != ErrPicture {
			t.Error(name, err)
		}
	}
}

func TestBankLink(t *testing.T) {
	gin.SetMode(gin.TestMode)
	eachDatabase(t, func(t *testing.T, db *sql.DB, dialect, table string) {
		answer := `{"responseCode":0,"data":{"shortLink":"https://bakong.example.com/abc"}}`
		bank := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
			body, _ := io.ReadAll(q.Body)
			if q.URL.Path != "/v1/generate_deeplink_by_qr" || !strings.Contains(string(body), `"qr":"000201`) || !strings.Contains(string(body), `"appDeepLinkCallback":"https://shop.example.com/khqr/`) {
				t.Error(q.URL.Path, string(body))
			}
			fmt.Fprint(w, answer)
		}))
		defer bank.Close()
		r := gin.New()
		m := New(Config{Router: r, DB: db, Dialect: dialect, Table: table, Account: "sok@aclb", Name: "Sok", API: bank.URL, URL: "https://shop.example.com/"})
		if err := m.Init(); err != nil {
			t.Fatal(err)
		}
		link, err := m.Pay(t.Context(), Order{Ref: "a", Amount: 500})
		if err != nil {
			t.Fatal(err)
		}
		ask := func() string {
			var out struct{ URL string }
			call(t, r, "GET", link+"/bank", 200, &out)
			return out.URL
		}
		if got := ask(); got != "https://bakong.example.com/abc" {
			t.Error(got)
		}
		for _, answer = range []string{`{"responseCode":1,"data":null}`, `{"data":{"shortLink":"javascript:alert(1)"}}`, `no`} {
			if got := ask(); got != "" {
				t.Error(answer, got)
			}
		}
		call(t, r, "GET", "/khqr/none/bank", 404, nil)
	})
}
