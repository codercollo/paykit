package mock

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/codercollo/paykit"
	"github.com/codercollo/paykit/money"
)

var (
	ErrInvalidSignature = errors.New("invalid webhook signature")
	ErrUnknownToken     = errors.New("unknown psp token")
	ErrUnknownRef       = errors.New("unknown payout reference")
)

type record struct {
	token  string
	status paykit.ProviderStatus
	err    error
}

type Provider struct {
	mu            sync.RWMutex
	name          string
	webhookSecret string
	byNonce       map[string]*record
	byToken       map[string]*record
	payouts       map[string]paykit.ProviderStatus
	seq           int64
}

func New(name, webhookSecret string) *Provider {
	if name == "" {
		name = "mock"
	}
	return &Provider{
		name:          name,
		webhookSecret: webhookSecret,
		byNonce:       make(map[string]*record),
		byToken:       make(map[string]*record),
		payouts:       make(map[string]paykit.ProviderStatus),
	}
}

func (p *Provider) Name() string {
	return p.name
}

// SetNextRegistrationError forces the next Register call for a specific nonce (or "*" for any) to return err.
func (p *Provider) SetRegistrationError(nonce string, err error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	rec, ok := p.byNonce[nonce]
	if !ok {
		rec = &record{}
		p.byNonce[nonce] = rec
	}
	rec.err = err
}

// SetOrderStatus updates the simulated PSP status for an already-registered token.
func (p *Provider) SetOrderStatus(token string, status paykit.ProviderStatus) error {
	p.mu.Lock()
	defer p.mu.Unlock()

	rec, ok := p.byToken[token]
	if !ok {
		return ErrUnknownToken
	}
	rec.status = status
	return nil
}

func (p *Provider) Register(_ context.Context, r paykit.RegisterRequest) (string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	nonce := r.Nonce
	if nonce == "" {
		nonce = r.PaymentOrderID
	}

	if wildcard, ok := p.byNonce["*"]; ok && wildcard.err != nil {
		err := wildcard.err
		wildcard.err = nil
		return "", err
	}

	if existing, ok := p.byNonce[nonce]; ok {
		if existing.err != nil {
			err := existing.err
			existing.err = nil
			return "", err
		}
		if existing.token != "" {
			return existing.token, nil
		}
	}

	p.seq++
	token := fmt.Sprintf("tok_%s_%d", p.name, p.seq)
	rec := &record{
		token:  token,
		status: paykit.ProviderStatusPending,
	}
	p.byNonce[nonce] = rec
	p.byToken[token] = rec
	return token, nil
}

func (p *Provider) Status(_ context.Context, token string) (paykit.ProviderStatus, error) {
	p.mu.RLock()
	defer p.mu.RUnlock()

	rec, ok := p.byToken[token]
	if !ok {
		return "", ErrUnknownToken
	}
	return rec.status, nil
}

func (p *Provider) SignWebhook(body []byte) string {
	mac := hmac.New(sha256.New, []byte(p.webhookSecret))
	mac.Write(body)
	return hex.EncodeToString(mac.Sum(nil))
}

func (p *Provider) ParseWebhook(r *http.Request, body []byte) (paykit.WebhookEvent, error) {
	sig := ""
	if r != nil {
		sig = r.Header.Get("X-Mock-Signature")
	}
	expected := p.SignWebhook(body)
	if !hmac.Equal([]byte(strings.TrimSpace(sig)), []byte(expected)) {
		return paykit.WebhookEvent{}, ErrInvalidSignature
	}

	var ev paykit.WebhookEvent
	if err := json.Unmarshal(bytes.TrimSpace(body), &ev); err != nil {
		return paykit.WebhookEvent{}, fmt.Errorf("decode mock webhook: %w", err)
	}
	if ev.PSP == "" {
		ev.PSP = p.name
	}
	if ev.OccurredAt.IsZero() {
		ev.OccurredAt = time.Now().UTC()
	}
	return ev, nil
}

// ParseSettlement reads CSV lines formatted as: payment_order_id,token,amount,currency,status
func (p *Provider) ParseSettlement(_ context.Context, rd io.Reader) ([]paykit.SettlementRecord, error) {
	cr := csv.NewReader(rd)
	rows, err := cr.ReadAll()
	if err != nil {
		return nil, fmt.Errorf("read settlement csv: %w", err)
	}

	out := make([]paykit.SettlementRecord, 0, len(rows))
	for i, row := range rows {
		if len(row) < 5 {
			return nil, fmt.Errorf("settlement row %d: expected 5 columns, got %d", i+1, len(row))
		}
		amt, err := money.Parse(strings.TrimSpace(row[2]), strings.TrimSpace(row[3]))
		if err != nil {
			return nil, fmt.Errorf("settlement row %d amount: %w", i+1, err)
		}
		out = append(out, paykit.SettlementRecord{
			PaymentOrderID: strings.TrimSpace(row[0]),
			Token:          strings.TrimSpace(row[1]),
			Amount:         amt,
			Status:         paykit.ProviderStatus(strings.ToUpper(strings.TrimSpace(row[4]))),
			SettledAt:      time.Now().UTC(),
		})
	}
	return out, nil
}

func (p *Provider) Execute(_ context.Context, r paykit.PayoutRequest) (string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	p.seq++
	ref := fmt.Sprintf("po_%s_%d", p.name, p.seq)
	p.payouts[ref] = paykit.ProviderStatusSuccess
	return ref, nil
}

func (p *Provider) PayoutStatus(_ context.Context, ref string) (paykit.ProviderStatus, error) {
	p.mu.RLock()
	defer p.mu.RUnlock()

	st, ok := p.payouts[ref]
	if !ok {
		return "", ErrUnknownRef
	}
	return st, nil
}
