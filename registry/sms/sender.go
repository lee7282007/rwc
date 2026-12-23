package sms

import (
	"crypto/rand"
	"fmt"
	"log"
	"math/big"
)

// Sender defines the interface for sending SMS verification codes.
type Sender interface {
	Send(phone, code string) error
}

// ConsoleSender prints codes to stdout (for development).
type ConsoleSender struct{}

func (s *ConsoleSender) Send(phone, code string) error {
	log.Printf("[SMS] Sending code %s to %s", code, phone)
	return nil
}

// GenerateCode returns a cryptographically random 6-digit code.
func GenerateCode() string {
	n, _ := rand.Int(rand.Reader, big.NewInt(1000000))
	return fmt.Sprintf("%06d", n.Int64())
}
