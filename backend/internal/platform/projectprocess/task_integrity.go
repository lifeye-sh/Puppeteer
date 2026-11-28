package projectprocess

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
)

func verifyTaskExecutable(file *os.File, expected string) error {
	h := sha256.New()
	if _, err := io.Copy(h, file); err != nil {
		return err
	}
	if hex.EncodeToString(h.Sum(nil)) != expected {
		return ErrInvalid
	}
	return nil
}
