// Package token provides access token caching for data plane operations.
//
// Access tokens are required for data plane operations (code execution, file operations, etc.)
// but acquiring them has different behaviors depending on the control plane backend:
//   - Cloud backend: Can call AcquireSandboxInstanceToken API to get a token at any time
//   - legacy backend: Token is only returned during instance creation
//
// This cache provides a persistent file-based storage to save instance ID to access token
// mappings, allowing CLI commands to retrieve tokens across invocations.
// Cross-process safety is ensured via flock file locking and atomic writes.
package token

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/gofrs/flock"
)

const (
	// CacheDir is the directory name under user home for storing cache files
	CacheDir = ".agr"
	// CacheFile is the filename for token cache
	CacheFile = "tokens.json"
	// CacheVersion is the current version of cache file format
	CacheVersion = 1
	// lockTimeout is the maximum wait time to acquire the file lock.
	lockTimeout = 3 * time.Second
	// lockRetryDelay is the interval between lock acquisition attempts.
	lockRetryDelay = 100 * time.Millisecond
)

// errCorruptCache marks unparseable cache content so readers can distinguish it
// from missing or unreadable files and fall back to the locked quarantine path.
var errCorruptCache = errors.New("token cache is corrupted")

// TokenEntry represents a cached access token
type TokenEntry struct {
	AccessToken string    `json:"access_token"`
	CreatedAt   time.Time `json:"created_at"`
}

// CacheData represents the structure of the cache file
type CacheData struct {
	Version int                    `json:"version"`
	Tokens  map[string]*TokenEntry `json:"tokens"`
}

// Cache manages instance access tokens with file-based persistence.
// It is safe for concurrent use both within a single process and across
// multiple processes via flock-based file locking.
type Cache struct {
	path     string // path to tokens.json
	lockPath string // path to tokens.json.lock
}

// NewCache creates a new token cache.
// The cache file is stored at ~/.agr/tokens.json
func NewCache() (*Cache, error) {
	cache, err := cacheLocation()
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(cache.path), 0700); err != nil {
		return nil, fmt.Errorf("failed to create cache directory: %w", err)
	}
	return cache, nil
}

func cacheLocation() (*Cache, error) {
	homeDir, err := os.UserHomeDir()
	if err != nil {
		return nil, fmt.Errorf("failed to get user home directory: %w", err)
	}
	path := filepath.Join(homeDir, CacheDir, CacheFile)
	return &Cache{path: path, lockPath: path + ".lock"}, nil
}

// InspectReadOnly counts cached tokens without creating directories, acquiring
// file locks or moving a corrupt cache. A missing cache counts as empty.
func InspectReadOnly() (int, error) {
	cache, err := cacheLocation()
	if err != nil {
		return 0, err
	}
	data, err := cache.readUnlocked()
	if err != nil {
		return 0, err
	}
	return len(data.Tokens), nil
}

// withLock acquires the file lock, runs fn, then releases the lock.
func (c *Cache) withLock(fn func() error) error {
	fl := flock.New(c.lockPath)
	ctx, cancel := context.WithTimeout(context.Background(), lockTimeout)
	defer cancel()
	locked, err := fl.TryLockContext(ctx, lockRetryDelay)
	if err != nil || !locked {
		return fmt.Errorf("failed to acquire token cache lock: %w", err)
	}
	defer func() { _ = fl.Unlock() }()
	return fn()
}

// readUnlocked reads the cache file without acquiring the file lock. Writes are
// published with an atomic rename, so a concurrent reader observes either the
// previous or the next complete file. Corruption is reported as an error so the
// caller can retry under the lock and run the quarantine path.
func (c *Cache) readUnlocked() (*CacheData, error) {
	if info, err := os.Lstat(c.path); err == nil && info.Mode()&os.ModeSymlink != 0 {
		return nil, fmt.Errorf("token cache file is a symlink (rejected for security): %s", c.path)
	}
	data, err := os.ReadFile(c.path)
	if err != nil {
		if os.IsNotExist(err) {
			return &CacheData{
				Version: CacheVersion,
				Tokens:  make(map[string]*TokenEntry),
			}, nil
		}
		return nil, fmt.Errorf("failed to read cache file: %w", err)
	}

	var cache CacheData
	if err := json.Unmarshal(data, &cache); err != nil {
		return nil, fmt.Errorf("%w: %w", errCorruptCache, err)
	}
	if cache.Version < CacheVersion {
		cache.Version = CacheVersion
	}
	if cache.Tokens == nil {
		cache.Tokens = make(map[string]*TokenEntry)
	}
	return &cache, nil
}

// loadLocked reads the cache file and returns the cache data.
// Must be called while holding the file lock.
func (c *Cache) loadLocked() (*CacheData, error) {
	if info, err := os.Lstat(c.path); err == nil && info.Mode()&os.ModeSymlink != 0 {
		return nil, fmt.Errorf("token cache file is a symlink (rejected for security): %s", c.path)
	}
	data, err := os.ReadFile(c.path)
	if err != nil {
		if os.IsNotExist(err) {
			return &CacheData{
				Version: CacheVersion,
				Tokens:  make(map[string]*TokenEntry),
			}, nil
		}
		return nil, fmt.Errorf("failed to read cache file: %w", err)
	}

	var cache CacheData
	if err := json.Unmarshal(data, &cache); err != nil {
		backupPath := c.path + fmt.Sprintf(".corrupt-%d", time.Now().Unix())
		_ = os.Rename(c.path, backupPath)
		return nil, fmt.Errorf("token cache is corrupted and was moved to %s: %w", backupPath, err)
	}

	// Handle version migration if needed
	if cache.Version < CacheVersion {
		cache.Version = CacheVersion
	}

	if cache.Tokens == nil {
		cache.Tokens = make(map[string]*TokenEntry)
	}

	return &cache, nil
}

// saveLocked writes the cache data to a temp file then atomically renames it.
// Must be called while holding the file lock.
func (c *Cache) saveLocked(cache *CacheData) error {
	if info, err := os.Lstat(c.path); err == nil && info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("token cache file is a symlink (rejected for security): %s", c.path)
	}
	data, err := json.MarshalIndent(cache, "", "  ")
	if err != nil {
		return fmt.Errorf("failed to marshal cache data: %w", err)
	}

	// Atomic write: write to temp file in same directory, then rename.
	dir := filepath.Dir(c.path)
	tmpFile, err := os.CreateTemp(dir, "tokens-*.json.tmp")
	if err != nil {
		return fmt.Errorf("failed to create temp file: %w", err)
	}
	tmpPath := tmpFile.Name()

	if _, err := tmpFile.Write(data); err != nil {
		_ = tmpFile.Close()
		_ = os.Remove(tmpPath)
		return fmt.Errorf("failed to write temp file: %w", err)
	}
	if err := tmpFile.Chmod(0600); err != nil {
		_ = tmpFile.Close()
		_ = os.Remove(tmpPath)
		return fmt.Errorf("failed to set temp file permissions: %w", err)
	}
	if err := tmpFile.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("failed to close temp file: %w", err)
	}

	if err := os.Rename(tmpPath, c.path); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("failed to rename temp file to cache file: %w", err)
	}

	return nil
}

// Get retrieves the access token for an instance.
// Returns the token and true if found, empty string and false otherwise.
func (c *Cache) Get(instanceID string) (string, bool) {
	cache, err := c.read()
	if err != nil {
		return "", false
	}
	entry, ok := cache.Tokens[instanceID]
	if !ok || entry == nil {
		return "", false
	}
	return entry.AccessToken, true
}

// Set stores the access token for an instance.
func (c *Cache) Set(instanceID, accessToken string) error {
	return c.withLock(func() error {
		cache, err := c.loadLocked()
		if err != nil {
			return err
		}
		cache.Tokens[instanceID] = &TokenEntry{
			AccessToken: accessToken,
			CreatedAt:   time.Now(),
		}
		return c.saveLocked(cache)
	})
}

// Delete removes the access token for an instance.
func (c *Cache) Delete(instanceID string) error {
	return c.withLock(func() error {
		cache, err := c.loadLocked()
		if err != nil {
			return err
		}
		delete(cache.Tokens, instanceID)
		return c.saveLocked(cache)
	})
}

// Clear removes all cached tokens.
func (c *Cache) Clear() error {
	return c.withLock(func() error {
		cache := &CacheData{
			Version: CacheVersion,
			Tokens:  make(map[string]*TokenEntry),
		}
		return c.saveLocked(cache)
	})
}

// List returns all cached instance IDs.
func (c *Cache) List() ([]string, error) {
	cache, err := c.read()
	if err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(cache.Tokens))
	for id := range cache.Tokens {
		ids = append(ids, id)
	}
	return ids, nil
}

func (c *Cache) read() (*CacheData, error) {
	if lockFreeReadSupported {
		cache, err := c.readUnlocked()
		if !errors.Is(err, errCorruptCache) {
			return cache, err
		}
		// Recheck under the lock before quarantining a file a writer may
		// already have replaced.
	}
	var cache *CacheData
	err := c.withLock(func() error {
		var err error
		cache, err = c.loadLocked()
		return err
	})
	return cache, err
}
