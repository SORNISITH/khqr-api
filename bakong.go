package khqrapi

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
)

// ask [Private]: asks Bakong if the KHQR is paid.
func (m *Module) ask(ctx context.Context, p Payment) (payer string, paid bool, err error) {
	body, err := json.Marshal(map[string]string{"md5": p.Hash})
	if err != nil {
		return "", false, err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, m.config.API+"/v1/check_transaction_by_md5", bytes.NewReader(body))
	if err != nil {
		return "", false, err
	}
	request.Header.Set("Authorization", "Bearer "+m.config.Token)
	request.Header.Set("Content-Type", "application/json")
	response, err := m.config.Client.Do(request)
	if err != nil {
		return "", false, err
	}
	defer response.Body.Close()
	var out struct {
		Code    *int   `json:"responseCode"`
		Message string `json:"responseMessage"`
		Error   int    `json:"errorCode"`
		Data    *struct {
			Payer    string      `json:"fromAccountId"`
			Currency string      `json:"currency"`
			Amount   json.Number `json:"amount"`
		} `json:"data"`
	}
	if err := json.NewDecoder(io.LimitReader(response.Body, 1<<20)).Decode(&out); err != nil || out.Code == nil {
		return "", false, fmt.Errorf("answer %d is not from Bakong; it refuses servers outside Cambodia", response.StatusCode)
	}
	// 1: not found yet, 3: the payment failed.
	if *out.Code != 0 && (out.Error == 1 || out.Error == 3) {
		return "", false, nil
	}
	if *out.Code != 0 || out.Data == nil {
		return "", false, fmt.Errorf("answer %d, error %d: %s", response.StatusCode, out.Error, out.Message)
	}
	amount, err := out.Data.Amount.Float64()
	if p.Currency == "USD" {
		amount *= 100
	}
	if err != nil || out.Data.Currency != p.Currency || math.Abs(amount-float64(p.Amount)) > 0.01 {
		return "", false, fmt.Errorf("paid %s %s does not match", out.Data.Amount, out.Data.Currency)
	}
	return out.Data.Payer[:min(len(out.Data.Payer), 100)], true, nil
}
