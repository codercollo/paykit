package auth

import (
	"errors"
	"fmt"
	"time"

	"github.com/o1egl/paseto"
)

var (
	ErrInvalidKeySize   = errors.New("paseto symmetric key must be exactly 32 bytes")
	ErrInvalidToken     = errors.New("invalid paseto token")
	ErrExpiredToken     = errors.New("paseto token has expired")
	ErrInsufficientRole = errors.New("token lacks required role")
)

type Claims struct {
	Subject   string    `json:"sub"`
	Roles     []string  `json:"roles,omitempty"`
	IssuedAt  time.Time `json:"iat"`
	ExpiredAt time.Time `json:"exp"`
}

func (c Claims) Valid() error {
	if c.Subject == "" {
		return fmt.Errorf("%w: missing subject", ErrInvalidToken)
	}
	if time.Now().UTC().After(c.ExpiredAt) {
		return ErrExpiredToken
	}
	return nil
}

func (c Claims) HasRole(required string) bool {
	for _, r := range c.Roles {
		if r == required || r == "admin" {
			return true
		}
	}
	return false
}

type TokenMaker struct {
	engine       *paseto.V2
	symmetricKey []byte
}

func NewTokenMaker(symmetricKey []byte) (*TokenMaker, error) {
	if len(symmetricKey) != 32 {
		return nil, fmt.Errorf("%w: got %d bytes", ErrInvalidKeySize, len(symmetricKey))
	}

	keyCopy := make([]byte, len(symmetricKey))
	copy(keyCopy, symmetricKey)

	return &TokenMaker{
		engine:       paseto.NewV2(),
		symmetricKey: keyCopy,
	}, nil
}

func (m *TokenMaker) CreateToken(subject string, roles []string, duration time.Duration) (string, *Claims, error) {
	if subject == "" {
		return "", nil, fmt.Errorf("%w: subject is required", ErrInvalidToken)
	}
	if duration <= 0 {
		duration = 15 * time.Minute
	}

	now := time.Now().UTC()
	roleCopy := make([]string, len(roles))
	copy(roleCopy, roles)

	claims := &Claims{
		Subject:   subject,
		Roles:     roleCopy,
		IssuedAt:  now,
		ExpiredAt: now.Add(duration),
	}

	token, err := m.engine.Encrypt(m.symmetricKey, claims, nil)
	if err != nil {
		return "", nil, fmt.Errorf("encrypt paseto token: %w", err)
	}

	return token, claims, nil
}

func (m *TokenMaker) VerifyToken(token string) (*Claims, error) {
	if token == "" {
		return nil, fmt.Errorf("%w: empty token", ErrInvalidToken)
	}

	var claims Claims
	var footer any
	if err := m.engine.Decrypt(token, m.symmetricKey, &claims, &footer); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidToken, err)
	}

	if err := claims.Valid(); err != nil {
		return nil, err
	}

	return &claims, nil
}

func Authorize(claims *Claims, requiredRole string) error {
	if claims == nil {
		return ErrInvalidToken
	}
	if requiredRole == "" {
		return nil
	}
	if !claims.HasRole(requiredRole) {
		return ErrInsufficientRole
	}
	return nil
}
