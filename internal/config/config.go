// Package config is the botfingers folder and what is kept in it: this computer's identity and the boards' keys.
package config

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// Home is the folder everything lives in: $BOTFINGERS_HOME, else %LOCALAPPDATA%\botfingers.
func Home() (string, error) {
	home := os.Getenv("BOTFINGERS_HOME")
	if home == "" {
		base, err := os.UserCacheDir()
		if err != nil {
			return "", err
		}
		home = filepath.Join(base, "botfingers")
	}
	return home, os.MkdirAll(home, 0o700)
}

// Board is one paired board.
type Board struct {
	Key  string `json:"key"` // hex
	Name string `json:"name,omitempty"`
}

// Config is config.json. It holds the pairing keys.
type Config struct {
	ClientID string           `json:"client_id"`
	Boards   map[string]Board `json:"boards"` // by board id (12 hex digits)
	path     string
	mu       sync.Mutex
}

// Load reads config.json in home, and makes the client id on first use.
func Load(home string) (*Config, error) {
	c := &Config{path: filepath.Join(home, "config.json")}
	raw, err := os.ReadFile(c.path)
	if err == nil {
		err = json.Unmarshal(raw, c)
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	if c.Boards == nil {
		c.Boards = map[string]Board{}
	}
	if len(c.ClientIDBytes()) != 16 {
		id := make([]byte, 16)
		if _, err := rand.Read(id); err != nil {
			return nil, err
		}
		c.ClientID = hex.EncodeToString(id)
		return c, c.save()
	}
	return c, nil
}

func (c *Config) ClientIDBytes() []byte {
	b, _ := hex.DecodeString(c.ClientID)
	return b
}

// save replaces the file in one step, readable by its owner only.
func (c *Config) save() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	raw, err := json.MarshalIndent(c, "", " ")
	if err != nil {
		return err
	}
	tmp := c.path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, c.path)
}

// Key is the key shared with a board, nil if not paired.
func (c *Config) Key(boardID []byte) []byte {
	c.mu.Lock()
	defer c.mu.Unlock()
	k, _ := hex.DecodeString(c.Boards[hex.EncodeToString(boardID)].Key)
	if len(k) != 32 {
		return nil
	}
	return k
}

func (c *Config) SetKey(boardID, k []byte, name string) error {
	c.mu.Lock()
	c.Boards[hex.EncodeToString(boardID)] = Board{Key: hex.EncodeToString(k), Name: name}
	c.mu.Unlock()
	return c.save()
}

func (c *Config) Forget(id string) error {
	c.mu.Lock()
	delete(c.Boards, id)
	c.mu.Unlock()
	return c.save()
}

// Match finds the paired boards for a full id or its last 4 digits, as in the board's name ("botfingers 6AD5").
// "" matches all.
func (c *Config) Match(sel string) []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	sel = strings.ToLower(sel)
	var out []string
	for id := range c.Boards {
		if sel == "" || id == sel || len(sel) == 4 && strings.HasSuffix(id, sel) {
			out = append(out, id)
		}
	}
	return out
}
