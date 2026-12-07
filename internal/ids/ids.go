// Package ids validates ParcelVault resource identifiers.
package ids

import "github.com/google/uuid"

// IsV7 reports whether value is a canonical UUIDv7.
func IsV7(value string) bool {
	id, err := uuid.Parse(value)
	return err == nil && id.Version() == 7 && id.Variant() == uuid.RFC4122 && id.String() == value
}
