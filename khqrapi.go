// Package khqrapi:
//
//	khqr := khqrapi.New(khqrapi.Config{Router: r, DB: db, Account: "sok_shop@aclb", Name: "Sok Shop", Token: os.Getenv("BAKONG_TOKEN"), OnPaid: save})
//	err := khqr.Init()
//	link, err := khqr.Pay(ctx, khqrapi.Order{Ref: "repair:K7QF-29XM", Title: "Repair K7QF-29XM", Amount: 1250})
//
// Routes: GET /khqr/:id  GET /khqr/:id/status  POST /khqr/:id/claim  GET /khqr/admin
// Custom: Config{QR: "text of the KHQR of your bank", CSS: ":root{--field:#7fd1c7}", Texts: map[string]string{"I have paid": "ខ្ញុំបានបង់ហើយ"}}
package khqrapi

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"time"

	dbtable "github.com/SORNISITH/db-table"
	"github.com/gin-gonic/gin"
	"rsc.io/qr"
)

// Payment [Public]: one KHQR with an amount.
type Payment struct {
	ID        string `json:"id" db:"id,key,size=26"`
	Ref       string `json:"ref" db:"ref,size=191,index"` // "repair:K7QF-29XM"
	Title     string `json:"title" db:"title,size=200"`
	Amount    int64  `json:"amount" db:"amount"` // cents of USD, or riel
	Currency  string `json:"currency" db:"currency,size=3"`
	Back      string `json:"back" db:"back,size=500"`
	Code      string `json:"-" db:"code,size=600"` // text of the KHQR
	Hash      string `json:"-" db:"hash,size=32"`
	Status    string `json:"status" db:"status,size=10,index"` // Open, Claimed or Paid
	Payer     string `json:"payer" db:"payer,size=100"`        // bank account, "" when marked by hand
	Seen      bool   `json:"-" db:"seen"`                      // the customer has opened the page
	Final     bool   `json:"-" db:"final"`                     // the last question to Bakong after the end is done
	Told      bool   `json:"-" db:"told"`                      // OnPaid is done
	Checks    int64  `json:"-" db:"checks"`
	CheckAt   int64  `json:"-" db:"check_at"` // not before
	CreatedAt int64  `json:"created_at" db:"created_at,index"`
	ExpiresAt int64  `json:"expires_at" db:"expires_at"`
	PaidAt    int64  `json:"paid_at" db:"paid_at"`
}

// Status of a payment.
const (
	Open    = "open"
	Claimed = "claimed" // the customer pressed "I have paid", the bank has not confirmed it
	Paid    = "paid"
)

// Order [Public]: what the customer pays for.
type Order struct {
	Ref      string // "repair:K7QF-29XM", your own name
	Title    string // "Repair K7QF-29XM"
	Amount   int64  // 1250 = $12.50; KHR: 50000 = 50000 riel
	Currency string // "USD" (default) | "KHR"
	Back     string // "/repair", link on the page after the payment
	Account  string // "ann_shop@aclb", another receiver than Config; or the text of a KHQR
	Name     string // "Ann Shop", with Account
	City     string // "Phnom Penh" (default), with Account
}

// Config [Public]: settings and dependencies.
type Config struct {
	Router   gin.IRouter                                // r, or nil -> no pages
	DB       *sql.DB                                    // required
	Dialect  string                                     // "sqlite" (default) | "postgres" | "mysql"
	Table    string                                     // "nz_khqr" (default)
	Prefix   string                                     // "/khqr" (default)
	Account  string                                     // "sok_shop@aclb", your Bakong account; "" without QR -> every Order needs its own
	Name     string                                     // "Sok Shop", with Account
	City     string                                     // "Phnom Penh" (default)
	QR       string                                     // text of the KHQR from your bank app, instead of Account, Name and City
	Token    string                                     // from https://api-bakong.nbc.gov.kh; "" -> you confirm each payment by hand
	API      string                                     // "https://api-bakong.nbc.gov.kh" (default)
	Client   *http.Client                               // 15 seconds timeout (default)
	Lifetime time.Duration                              // 15 * time.Minute (default)
	OnPaid   func(ctx context.Context, p Payment) error // save it in your order; can run twice, an error runs it again
	OnClaim  func(ctx context.Context, p Payment)       // the bank does not confirm it: tell the shop to look
	Admin    gin.HandlerFunc                            // perms.Require("payments", "manage"); nil -> no list for the shop
	URL      string                                     // "https://example.com": button "Open the Bakong app" on a phone; "" -> no button
	Icon     string                                     // "https://example.com/logo.png", shown in the Bakong app
	Lang     string                                     // "en" (default)
	Texts    map[string]string                          // {"I have paid": "ខ្ញុំបានបង់ហើយ"}, English text -> your text
	CSS      string                                     // ":root{--field:#7fd1c7}"
	Logger   *slog.Logger                               // slog.Default() (default)
}

// Module [Public]: takes KHQR payments into your own bank account.
type Module struct {
	config   Config
	receiver receiver
	table    dbtable.Table[Payment]
}

// ErrNotFound [Public]: no such payment.
var ErrNotFound = errors.New("khqr-api: payment not found")

// maxChecks [Private]: questions to Bakong for one payment, it allows about 100 a day.
const maxChecks = 6

// ConfigFromEnv [Public]: reads KHQR_ACCOUNT, KHQR_NAME, KHQR_CITY, KHQR_QR, BAKONG_TOKEN and BAKONG_API.
func ConfigFromEnv() Config {
	env := func(name string) string { return strings.TrimSpace(os.Getenv(name)) }
	return Config{Account: env("KHQR_ACCOUNT"), Name: env("KHQR_NAME"), City: env("KHQR_CITY"), QR: env("KHQR_QR"), Token: env("BAKONG_TOKEN"), API: env("BAKONG_API")}
}

// New [Public]: creates the module.
func New(config Config) *Module {
	or := func(value *string, fallback string) {
		if *value == "" {
			*value = fallback
		}
	}
	or(&config.Dialect, "sqlite")
	or(&config.Table, "nz_khqr")
	or(&config.Prefix, "/khqr")
	or(&config.City, "Phnom Penh")
	or(&config.API, "https://api-bakong.nbc.gov.kh")
	or(&config.Lang, "en")
	config.API = strings.TrimRight(config.API, "/")
	if config.Client == nil {
		config.Client = &http.Client{Timeout: 15 * time.Second}
	}
	if config.Lifetime == 0 {
		config.Lifetime = 15 * time.Minute
	}
	if config.Texts == nil {
		config.Texts = map[string]string{}
	}
	if config.Logger == nil {
		config.Logger = slog.Default()
	}
	return &Module{config: config, table: dbtable.Table[Payment]{DB: config.DB, Dialect: config.Dialect, Name: config.Table}}
}

// Init [Public]: checks the settings, creates the table and mounts the pages.
func (m *Module) Init() error {
	c := m.config
	if c.DB == nil {
		return errors.New("khqr-api: DB is required")
	}
	if c.Lifetime < 3*time.Minute || c.Lifetime > 24*time.Hour {
		return errors.New("khqr-api: Lifetime must be 3 minutes to 24 hours")
	}
	var err error
	if c.Account != "" || c.Name != "" || c.QR != "" {
		if m.receiver, err = c.receiver(); err != nil {
			return err
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	if err := m.table.Sync(ctx); err != nil {
		return fmt.Errorf("khqr-api: %w", err)
	}
	if c.Router == nil {
		return nil
	}
	return m.mount()
}

// Create [Public]: returns the payment of an order; the same order gets the same code until it is too old.
func (m *Module) Create(ctx context.Context, o Order) (Payment, error) {
	if o.Currency == "" {
		o.Currency = "USD"
	}
	if o.Currency != "USD" && o.Currency != "KHR" || o.Amount < 1 || o.Amount > 1_000_000_000 {
		return Payment{}, errors.New("khqr-api: Amount must be above 0, in USD cents or KHR")
	}
	if o.Ref == "" || len(o.Ref) > 191 || len([]rune(o.Title)) > 200 || len(o.Back) > 500 {
		return Payment{}, errors.New("khqr-api: Ref is required; Ref, Title or Back is too long")
	}
	to := m.receiver
	if o.Account != "" {
		var err error
		if to, err = receiverOf(o.Account, o.Name, o.City); err != nil {
			return Payment{}, err
		}
	}
	if to.account == "" {
		return Payment{}, errors.New("khqr-api: Account is required, in Config or in the Order")
	}
	now := time.Now()
	// A claimed payment, or a paid one the app does not know yet, stays: a second code could be paid twice.
	old, err := m.table.Find(ctx, "WHERE ref = ? AND amount = ? AND currency = ? AND (status = ? AND expires_at > ? OR status = ? AND created_at > ? OR status = ? AND told = ?) ORDER BY paid_at DESC, created_at DESC LIMIT 1",
		o.Ref, o.Amount, o.Currency, Open, now.Add(2*time.Minute).UnixMilli(), Claimed, now.Add(-24*time.Hour).UnixMilli(), Paid, false)
	if err != nil {
		return Payment{}, err
	}
	if len(old) > 0 && (old[0].Status != Open || strings.Contains(old[0].Code, to.account)) {
		return old[0], nil
	}
	id, end := rand.Text(), now.Add(m.config.Lifetime)
	code := to.code(o.Amount, o.Currency, id[:8], now, end)
	p := Payment{ID: id, Ref: o.Ref, Title: o.Title, Amount: o.Amount, Currency: o.Currency, Back: o.Back, Code: code, Hash: hash(code), Status: Open,
		CreatedAt: now.UnixMilli(), ExpiresAt: end.UnixMilli()}
	if _, err := qr.Encode(code, qr.M); err != nil {
		return Payment{}, fmt.Errorf("khqr-api: %w", err)
	}
	return p, m.table.Insert(ctx, p)
}

// Pay [Public]: returns the page where the customer pays an order.
func (m *Module) Pay(ctx context.Context, o Order) (string, error) {
	p, err := m.Create(ctx, o)
	return m.base() + "/" + p.ID, err
}

// Payment [Public]: returns one payment.
func (m *Module) Payment(ctx context.Context, id string) (Payment, error) {
	found, err := m.table.Find(ctx, "WHERE id = ?", id)
	if err == nil && len(found) == 0 {
		err = ErrNotFound
	}
	if err != nil {
		return Payment{}, err
	}
	return found[0], nil
}

// Payments [Public]: returns 50 payments, newest first; status "" = all.
func (m *Module) Payments(ctx context.Context, status string, page int) ([]Payment, error) {
	where, args := "", []any{}
	if status != "" {
		where, args = "WHERE status = ? ", []any{status}
	}
	return m.table.Find(ctx, where+"ORDER BY created_at DESC, id LIMIT 50 OFFSET ?", append(args, (min(max(page, 1), 1_000_000)-1)*50)...)
}

// MarkPaid [Public]: confirms a payment and calls OnPaid; payer is the bank account, or "" by hand.
func (m *Module) MarkPaid(ctx context.Context, id, payer string) (Payment, error) {
	n, err := m.table.Exec(ctx, "UPDATE {t} SET status = ?, payer = ?, paid_at = ? WHERE id = ? AND status <> ?", Paid, payer, time.Now().UnixMilli(), id, Paid)
	if err != nil {
		return Payment{}, err
	}
	p, err := m.Payment(ctx, id)
	if err == nil && n == 1 {
		// Run tries it again after an error.
		if err := m.tell(ctx, p); err != nil {
			m.config.Logger.Error("khqr-api: OnPaid", "payment", p.ID, "error", err)
		}
	}
	return p, err
}

// Confirm [Public]: the shop found the money of an order itself; its page says "paid", OnPaid does not run.
func (m *Module) Confirm(ctx context.Context, ref string) error {
	_, err := m.table.Exec(ctx, "UPDATE {t} SET status = ?, told = ?, paid_at = ? WHERE ref = ? AND status = ?", Paid, true, time.Now().UnixMilli(), ref, Claimed)
	return err
}

// tell [Private]: gives a paid payment to the app.
func (m *Module) tell(ctx context.Context, p Payment) error {
	ctx = context.WithoutCancel(ctx)
	if m.config.OnPaid != nil {
		if err := m.config.OnPaid(ctx, p); err != nil {
			return err
		}
	}
	_, err := m.table.Exec(ctx, "UPDATE {t} SET told = ? WHERE id = ?", true, p.ID)
	return err
}

// Delete [Public]: removes a payment that never came.
func (m *Module) Delete(ctx context.Context, id string) error {
	n, err := m.table.Exec(ctx, "DELETE FROM {t} WHERE id = ? AND status <> ?", id, Paid)
	if err == nil && n == 0 {
		return ErrNotFound
	}
	return err
}

// Claim [Public]: the customer says "I have paid"; asks Bakong.
func (m *Module) Claim(ctx context.Context, id string) (Payment, error) {
	n, err := m.table.Exec(ctx, "UPDATE {t} SET status = ? WHERE id = ? AND status = ?", Claimed, id, Open)
	if err != nil {
		return Payment{}, err
	}
	p, err := m.check(ctx, id)
	if err == nil && n == 1 && m.config.Token == "" && m.config.OnClaim != nil {
		m.config.OnClaim(context.WithoutCancel(ctx), p)
	}
	return p, err
}

// check [Private]: asks Bakong for a claimed payment, each time after a longer break.
func (m *Module) check(ctx context.Context, id string) (Payment, error) {
	p, err := m.Payment(ctx, id)
	now := time.Now()
	if err != nil || p.Status != Claimed || m.config.Token == "" || p.Checks >= maxChecks || p.CheckAt > now.UnixMilli() {
		return p, err
	}
	// Only one of several requests at the same time asks.
	n, err := m.table.Exec(ctx, "UPDATE {t} SET checks = checks + 1, check_at = ? WHERE id = ? AND checks = ?", now.Add(5*time.Second<<p.Checks).UnixMilli(), id, p.Checks)
	if err != nil || n == 0 {
		return p, err
	}
	// The answer is saved even when the customer closes the page.
	ctx = context.WithoutCancel(ctx)
	payer, paid, err := m.ask(ctx, p)
	if err != nil {
		m.config.Logger.Error("khqr-api: Bakong", "payment", id, "error", err)
	}
	if paid {
		return m.MarkPaid(ctx, id, payer)
	}
	if p.Checks++; p.Checks == maxChecks && m.config.OnClaim != nil {
		m.config.OnClaim(ctx, p)
	}
	return p, nil
}

// Run [Public]: finds payments of customers who closed the page, and repeats OnPaid after an error; call it every 10 minutes.
func (m *Module) Run(ctx context.Context) error {
	untold, err := m.table.Find(ctx, "WHERE status = ? AND told = ? ORDER BY paid_at LIMIT 100", Paid, false)
	if err != nil {
		return err
	}
	var errs []error
	for _, p := range untold {
		// MarkPaid of another request can still be busy with a new one.
		if time.Since(time.UnixMilli(p.PaidAt)) > time.Minute {
			errs = append(errs, m.tell(ctx, p))
		}
	}
	if m.config.Token == "" {
		return errors.Join(errs...)
	}
	late, err := m.table.Find(ctx, "WHERE status <> ? AND seen = ? AND final = ? AND expires_at < ? AND check_at < ? ORDER BY expires_at LIMIT 20", Paid, true, false, time.Now().Add(-time.Minute).UnixMilli(), time.Now().UnixMilli())
	if err != nil {
		return errors.Join(append(errs, err)...)
	}
	failed := 0
	for _, p := range late {
		payer, paid, err := m.ask(ctx, p)
		if err != nil {
			// This one waits an hour, so it does not block the others; after 3 Bakong is not reachable.
			_, saveErr := m.table.Exec(ctx, "UPDATE {t} SET check_at = ? WHERE id = ?", time.Now().Add(time.Hour).UnixMilli(), p.ID)
			errs = append(errs, fmt.Errorf("khqr-api: payment %s: %w", p.ID, err), saveErr)
			if failed++; failed == 3 {
				break
			}
			continue
		}
		if paid {
			_, err = m.MarkPaid(ctx, p.ID, payer)
		} else {
			_, err = m.table.Exec(ctx, "UPDATE {t} SET final = ? WHERE id = ?", true, p.ID)
		}
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}
