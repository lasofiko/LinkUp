package domain

import "strings"

type Interest string

const (
	MaxProfileInterests = 100
	MaxInterestBytes    = 128
)

func NewInterest(value string) (Interest, error) {
	value = strings.TrimSpace(value)

	if value == "" {
		return "", ErrEmptyInterest
	}

	return Interest(value), nil
}
