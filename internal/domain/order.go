package domain

import (
	"errors"
	"fmt"
	"time"
)

type OrderStatus string

const (
	StatusNotStarted OrderStatus = "NOT_STARTED"
	StatusExecuting  OrderStatus = "EXECUTING"
	StatusPending    OrderStatus = "PENDING"
	StatusSuccess    OrderStatus = "SUCCESS"
	StatusFailed     OrderStatus = "FAILED"
)

var (
	ErrInvalidTransition = errors.New("invalid order state transition")
	ErrUnknownStatus     = errors.New("unknown order status")
)

var allowedTransitions = map[OrderStatus]map[OrderStatus]bool{
	StatusNotStarted: {
		StatusExecuting: true,
		StatusFailed:    true,
	},
	StatusExecuting: {
		StatusPending: true,
		StatusSuccess: true,
		StatusFailed:  true,
	},
	StatusPending: {
		StatusExecuting: true,
		StatusSuccess:   true,
		StatusFailed:    true,
	},
	StatusSuccess: {},
	StatusFailed:  {},
}

func (s OrderStatus) Valid() bool {
	_, ok := allowedTransitions[s]
	return ok
}

func (s OrderStatus) Terminal() bool {
	return s == StatusSuccess || s == StatusFailed
}

func CanTransition(from, to OrderStatus) bool {
	targets, ok := allowedTransitions[from]
	if !ok {
		return false
	}
	return targets[to]
}

func ValidateTransition(from, to OrderStatus) error {
	if !from.Valid() {
		return fmt.Errorf("%w: from %q", ErrUnknownStatus, from)
	}
	if !to.Valid() {
		return fmt.Errorf("%w: to %q", ErrUnknownStatus, to)
	}
	if !CanTransition(from, to) {
		return fmt.Errorf("%w: %s -> %s", ErrInvalidTransition, from, to)
	}
	return nil
}

type OrderEvent struct {
	ID             int64
	PaymentOrderID string
	FromStatus     OrderStatus
	ToStatus       OrderStatus
	Source         string
	Detail         []byte
	CreatedAt      time.Time
}
