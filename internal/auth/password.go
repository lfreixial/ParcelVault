package auth

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"

	"golang.org/x/crypto/argon2"
)

const (
	MinPasswordCharacters = 15
	MaxPasswordBytes      = 1024
	passwordPrefix        = "$argon2id$v=19$m=65536,t=3,p=2$"
)

var (
	ErrInvalidCredentials = errors.New("invalid account input")
	usernamePattern       = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{2,31}$`)
)

func ValidateCredentials(username, password string) error {
	switch {
	case !usernamePattern.MatchString(username):
		return fmt.Errorf("%w: username must be 3–32 lowercase ASCII letters, digits, underscores or hyphens and start with a letter or digit", ErrInvalidCredentials)
	case len(password) > MaxPasswordBytes:
		return fmt.Errorf("%w: password must be at most %d UTF-8 bytes", ErrInvalidCredentials, MaxPasswordBytes)
	case !utf8.ValidString(password) || strings.ContainsAny(password, "\r\n"):
		return fmt.Errorf("%w: password must be a single line of valid UTF-8 text", ErrInvalidCredentials)
	case utf8.RuneCountInString(password) < MinPasswordCharacters:
		return fmt.Errorf("%w: password must contain at least %d characters", ErrInvalidCredentials, MinPasswordCharacters)
	}
	return nil
}

func hashPassword(password string) string {
	var salt [16]byte
	rand.Read(salt[:])
	hash := derivePassword(password, salt[:])
	return passwordPrefix + base64.RawStdEncoding.EncodeToString(salt[:]) + "$" + base64.RawStdEncoding.EncodeToString(hash)
}

func verifyPassword(password, encoded string) bool {
	value, ok := strings.CutPrefix(encoded, passwordPrefix)
	saltText, hashText, separated := strings.Cut(value, "$")
	var salt [16]byte
	var hash [32]byte
	valid := false
	encoding := base64.RawStdEncoding.Strict()
	if ok && separated && len(saltText) == encoding.EncodedLen(len(salt)) && len(hashText) == encoding.EncodedLen(len(hash)) {
		_, saltErr := encoding.Decode(salt[:], []byte(saltText))
		_, hashErr := encoding.Decode(hash[:], []byte(hashText))
		valid = saltErr == nil && hashErr == nil
	}
	// Do the same expensive derivation for unknown usernames.
	match := subtle.ConstantTimeCompare(derivePassword(password, salt[:]), hash[:]) == 1
	return valid && match
}

func derivePassword(password string, salt []byte) []byte {
	return argon2.IDKey([]byte(password), salt, 3, 64*1024, 2, 32)
}
