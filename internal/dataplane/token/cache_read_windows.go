//go:build windows

package token

// Windows opens cache files without FILE_SHARE_DELETE, so readers use the
// writer lock to avoid blocking replacement of the cache file.
const lockFreeReadSupported = false
