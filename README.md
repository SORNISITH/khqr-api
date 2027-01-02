# khqr-api: KHQR payments into your own bank account

**[Example](https://sornisith.github.io/example/khqr-api)**

Makes a KHQR with the exact amount for any order and a page to pay it. The money goes directly to your bank account. Bakong confirms the payment, or you confirm it by hand. Works with SQLite, PostgreSQL and MySQL.

![Payment page](screenshot.png)

## Configuration

```go
khqr := khqrapi.New(khqrapi.Config{
	Router: r, DB: db.DB, Dialect: string(db.Dialect), Admin: perms.Require("payments", "manage"),
	Account: "sok_shop@aclb", Name: "Sok Shop", Token: os.Getenv("BAKONG_TOKEN"),
	OnPaid: func(ctx context.Context, p khqrapi.Payment) error { return markOrderPaid(ctx, p.Ref, p.Amount) },
})
err := khqr.Init()
jobs.Every("khqr", 10*time.Minute, khqr.Run)

link, err := khqr.Pay(ctx, khqrapi.Order{Ref: "repair:" + t.Code, Title: "Repair " + t.Code, Amount: 1250, Back: "/repair"}) // $12.50
```

### Config

| Field | Type | Default |
| --- | --- | --- |
| `DB` | `*sql.DB` | required |
| `Account` | `string` | `"name@bank"`; without it and `QR` every `Order` needs its own `Account` |
| `Name` | `string` | required with `Account`: English letters, 25 at most |
| `City` | `string` | `"Phnom Penh"` |
| `QR` | `string` | none; text of the KHQR from your bank app, instead of the three above |
| `Token` | `string` | none = confirm by hand; from <https://api-bakong.nbc.gov.kh/register> |
| `API` | `string` | `"https://api-bakong.nbc.gov.kh"` |
| `Client` | `*http.Client` | 15 seconds timeout |
| `Router` | `gin.IRouter` | none = no pages |
| `Dialect` | `string` | `"sqlite"`, `"postgres"`, `"mysql"` |
| `Table` | `string` | `"nz_khqr"` |
| `Prefix` | `string` | `"/khqr"` |
| `Lifetime` | `time.Duration` | `15 * time.Minute` |
| `OnPaid` | `func(ctx, p Payment) error` | none; can run twice, an error runs it again |
| `OnClaim` | `func(ctx, p Payment)` | none; the customer says it is paid and nobody confirms it |
| `Admin` | `gin.HandlerFunc` | none = no list for the shop |
| `Lang` `Texts` `CSS` | `string` `map[string]string` `string` | English |
| `URL` `Icon` | `string` | none; `"https://example.com"` `"https://example.com/logo.png"`: button "Open the Bakong app" on a phone, when Bakong gives a link |
| `Logger` | `*slog.Logger` | `slog.Default()` |

| Environment | Field |
| --- | --- |
| `KHQR_ACCOUNT` `KHQR_NAME` `KHQR_CITY` | `Account` `Name` `City` |
| `KHQR_QR` | `QR` |
| `BAKONG_TOKEN` `BAKONG_API` | `Token` `API` |

## Custom

```go
// the money goes to a seller, not to you
link, err := khqr.Pay(ctx, khqrapi.Order{Ref: "order:" + o.ID, Title: "Order", Amount: 1250, Account: "ann_shop@aclb", Name: "Ann Shop"})
err = khqrapi.Check("ann_shop@aclb", "Ann Shop", "Phnom Penh") // before you save an account
account, name, err := khqrapi.Read(picture) // JPEG or PNG of a KHQR, account is for Order.Account
png, id, owner, err := khqrapi.Picture(account, "Ann Shop", "")  // KHQR without an amount, id is "ann_shop@aclb"
err = khqr.Confirm(ctx, "order:"+o.ID)                         // the seller found the money, OnPaid does not run
```

```go
// a pay button in repair-api; print-api has the same Links
repairapi.Config{Links: func(ctx context.Context, t repairapi.Ticket) []repairapi.Link {
	if t.Price == 0 || t.Agreed != t.Price || t.Paid >= t.Price {
		return nil
	}
	url, err := khqr.Pay(ctx, khqrapi.Order{Ref: "repair:" + t.Code, Title: "Repair " + t.Code, Amount: t.Price - t.Paid, Back: "/repair"})
	if err != nil {
		return nil
	}
	return []repairapi.Link{{Text: "Pay with KHQR", URL: url}}
}}

// OnPaid can run twice: set the amount, do not add it
khqrapi.Config{OnPaid: func(ctx context.Context, p khqrapi.Payment) error {
	_, err := repairs.Change(ctx, strings.TrimPrefix(p.Ref, "repair:"), func(t *repairapi.Ticket) error { t.Paid = max(t.Paid, p.Amount); return nil })
	return err
}}

khqrapi.Config{CSS: ":root{--field:#7fd1c7;--on-field:#06302b}", Texts: map[string]string{"I have paid": "ខ្ញុំបានបង់ហើយ"}}
```

## Theme

Colors, font, gap, corners, borders and shadows come from [theme-ui](https://github.com/SORNISITH/theme-ui). Without it: the default look, light or dark.

```go
themeui.New(themeui.Config{Router: router, Theme: themeui.Nord}).Init() // all UI modules
khqrapi.Config{CSS: themeui.Dracula.CSS()}   // only this one
```

## API

- `khqrapi.New(config Config) *Module`, `(m *Module) Init() error`, `ConfigFromEnv() Config`
- `Pay(ctx, Order) (link string, err error)`, `Create(ctx, Order) (Payment, error)`: the same order gets the same code
- `Payment(ctx, id) (Payment, error)`, `Payments(ctx, status, page) ([]Payment, error)`
- `Claim(ctx, id) (Payment, error)`, `MarkPaid(ctx, id, payer) (Payment, error)`, `Delete(ctx, id) error`
- `Run(ctx) error`: finds payments of closed pages, repeats `OnPaid` after an error

## Endpoints

| Method | Path | Returns |
| --- | --- | --- |
| `GET` | `/khqr/:id` | payment page |
| `GET` | `/khqr/:id/code.png` | the KHQR |
| `GET` | `/khqr/:id/status` | `{"status": "open"}`, `"claimed"` or `"paid"` |
| `GET` | `/khqr/:id/bank` | `{"url": "https://..."}`: opens the Bakong app, `""` = no link |
| `POST` | `/khqr/:id/claim` | "I have paid": asks Bakong |
| `GET` | `/khqr/admin` | payments of the shop |
| `GET` | `/khqr/admin/payments?status=claimed&page=1` | payments, newest first |
| `POST` | `/khqr/admin/payments/:id` | confirms a payment by hand |
| `DELETE` | `/khqr/admin/payments/:id` | removes a payment that never came |

## Limits

- Bakong allows about 100 questions a day for one token: the module asks 6 times at most for one payment, and only after "I have paid" or at the end of a code.
- Bakong can refuse servers outside Cambodia. Then confirm by hand, or set `API` to your own server in Cambodia that passes the questions on.
- The token ends after some time: get a new one on the Bakong page.
- On a phone: "Open the Bakong app" needs `https` and a link from Bakong, "Choose your bank app" needs `https`, "Open ABA" needs the ABA app.
- No refunds: send the money back in your bank app.
- Test with a small real payment first. Not an official product of the National Bank of Cambodia.
