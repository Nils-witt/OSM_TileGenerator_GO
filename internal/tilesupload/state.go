package tilesupload

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
)

// state is an unfinished upload, kept in the state file between runs.
type state struct {
	Server   string `json:"server"`
	MapID    string `json:"mapId"`
	UploadID string `json:"uploadId"`
	Size     int64  `json:"size"`
	SHA256   string `json:"sha256"`
}

// resumes reports whether s is an upload of the same archive to the same map,
// which a run can continue instead of starting over.
func (s state) resumes(server, mapID string, size int64, digest string) bool {
	return s.UploadID != "" && s.Server == server && s.MapID == mapID && s.Size == size && s.SHA256 == digest
}

// loadState returns the zero state if path doesn't exist or is unreadable:
// at worst the upload starts over.
func loadState(path string) state {
	data, err := os.ReadFile(path)
	if err != nil {
		return state{}
	}

	var s state
	if err := json.Unmarshal(data, &s); err != nil {
		return state{}
	}

	return s
}

// saveState writes s through a temporary file, so a crash mid-write leaves
// the previous state rather than a torn one.
func saveState(path string, s state) error {
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return fmt.Errorf("encode upload state: %w", err)
	}

	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return fmt.Errorf("write upload state: %w", err)
	}

	if err := os.Rename(tmp, path); err != nil {
		return fmt.Errorf("write upload state: %w", err)
	}

	return nil
}

func removeState(path string) error {
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("remove upload state: %w", err)
	}

	return nil
}

// hashFile returns the size and lowercase hex SHA-256 of the file at path.
func hashFile(path string) (int64, string, error) {
	f, err := os.Open(path)
	if err != nil {
		return 0, "", fmt.Errorf("open archive: %w", err)
	}

	defer func() { _ = f.Close() }()

	h := sha256.New()

	n, err := io.Copy(h, f)
	if err != nil {
		return 0, "", fmt.Errorf("hash archive: %w", err)
	}

	return n, hex.EncodeToString(h.Sum(nil)), nil
}
