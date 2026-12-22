package provider

import (
	"errors"
	"net/url"
	"path"
	"path/filepath"
	"strings"
)

// A document's storage key is its file's path under DATA_DIR, which also holds
// server.db and the household databases. Every key is
// attachments/<space id>/<name>, whoever wrote it, except the one that says
// there is no file.

const (
	documentKeyRoot = "attachments"
	noFileKeyPrefix = "simplifi-import:"
)

// ErrDocumentKey is a storage key that does not name a file in the attachments.
var ErrDocumentKey = errors.New("storage: the key names nothing in the attachments")

// SimplifiDocumentKey is the key of a document a Simplifi export lists without
// its file. It names the Simplifi document and never a path.
func SimplifiDocumentKey(documentID string) string {
	return noFileKeyPrefix + url.PathEscape(documentID)
}

// DocumentKeyHasNoFile reports whether a key is SimplifiDocumentKey's.
func DocumentKeyHasNoFile(key string) bool { return strings.HasPrefix(key, noFileKeyPrefix) }

// DocumentPath is where a storage key's file is, or ErrDocumentKey.
func DocumentPath(dataDir, key string) (string, error) {
	parts := strings.Split(key, "/")
	if len(parts) != 3 || parts[0] != documentKeyRoot || path.Clean(key) != key ||
		!filepath.IsLocal(filepath.FromSlash(key)) || strings.ContainsAny(key, "\\\x00") {
		return "", ErrDocumentKey
	}
	return filepath.Join(dataDir, filepath.FromSlash(key)), nil
}
