package auth

import (
	"errors"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	minEmailLen      = 3
	maxEmailLen      = 254
	maxEmailLocalLen = 64
)

// ErrInvalidEmail is returned when an email address fails canonical validation.
var ErrInvalidEmail = errors.New("auth: invalid email address")

// NormalizeEmail trims surrounding whitespace, lowercases, and validates an
// email address against Faro's canonical constraints (matching public.owners).
func NormalizeEmail(raw string) (string, error) {
	s := strings.ToLower(strings.TrimSpace(raw))
	n := utf8.RuneCountInString(s)
	if n < minEmailLen || n > maxEmailLen {
		return "", ErrInvalidEmail
	}
	for _, r := range s {
		if unicode.IsSpace(r) || unicode.IsControl(r) {
			return "", ErrInvalidEmail
		}
	}
	local, domain, ok := strings.Cut(s, "@")
	if !ok || strings.ContainsRune(domain, '@') {
		return "", ErrInvalidEmail
	}
	if len(local) == 0 || utf8.RuneCountInString(local) > maxEmailLocalLen {
		return "", ErrInvalidEmail
	}
	if len(domain) == 0 || strings.HasPrefix(domain, ".") || strings.HasSuffix(domain, ".") || strings.Contains(domain, "..") {
		return "", ErrInvalidEmail
	}
	return s, nil
}
