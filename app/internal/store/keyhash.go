package store

import (
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"fmt"
	"strings"
)

// ensureSalt reads the per-install salt, generating and storing it on first use.
func ensureSalt(db *sql.DB) (string, error) {
	var salt string
	err := db.QueryRow(`SELECT salt FROM instance WHERE id = 1`).Scan(&salt)
	if err == sql.ErrNoRows {
		buffer := make([]byte, 32)
		if _, err := rand.Read(buffer); err != nil {
			return "", fmt.Errorf("generate salt: %w", err)
		}
		salt = hex.EncodeToString(buffer)
		if _, err := db.Exec(`INSERT INTO instance (id, salt) VALUES (1, $1)`, salt); err != nil {
			return "", fmt.Errorf("write salt: %w", err)
		}
		return salt, nil
	}
	if err != nil {
		return "", fmt.Errorf("read salt: %w", err)
	}
	return salt, nil
}

// KeyID is the stable, non-reversible id of an API key:
// hex(sha256(instance_salt || token)). The raw key never leaves this call.
func (s *Store) KeyID(token string) string {
	sum := sha256.Sum256([]byte(s.salt + strings.TrimSpace(token)))
	return hex.EncodeToString(sum[:])
}
