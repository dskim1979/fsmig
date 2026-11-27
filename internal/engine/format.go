package engine

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
)

// FileSHA256 returns the hex SHA-256 of a file (used to make sure every
// host runs exactly the same build).
func FileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// HumanBytes and Commas format numbers for console output.
func HumanBytes(n int64) string { return humanBytes(n) }
func Commas(n int64) string     { return commas(n) }
