package provider

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func newLocalStorage(t *testing.T) *LocalStorage {
	t.Helper()
	return &LocalStorage{BasePath: t.TempDir()}
}

func TestUploadWritesTheFileAndReportsItsSize(t *testing.T) {
	storage := newLocalStorage(t)
	stored, err := storage.Upload(context.Background(), "attachments/space/a.pdf", []byte("hello"), "application/pdf")
	require.NoError(t, err)
	require.Equal(t, StoredFile{StorageKey: "attachments/space/a.pdf", Size: 5, ContentType: "application/pdf"}, stored)

	onDisk, err := os.ReadFile(filepath.Join(storage.BasePath, "attachments", "space", "a.pdf"))
	require.NoError(t, err)
	require.Equal(t, "hello", string(onDisk))
}

func TestUploadCreatesTheParentDirectories(t *testing.T) {
	storage := newLocalStorage(t)
	_, err := storage.Upload(context.Background(), "attachments/space/d.txt", []byte("x"), "text/plain")
	require.NoError(t, err)

	data, err := storage.Download(context.Background(), "attachments/space/d.txt")
	require.NoError(t, err)
	require.Equal(t, "x", string(data))
}

func TestDownloadingAMissingKeyIsNotFoundNotAStorageFailure(t *testing.T) {
	storage := newLocalStorage(t)
	_, err := storage.Download(context.Background(), "attachments/space/nope.pdf")
	require.ErrorIs(t, err, ErrFileNotFound)
}

func TestDeleteIsSafeToRetry(t *testing.T) {
	storage := newLocalStorage(t)
	_, err := storage.Upload(context.Background(), "attachments/space/a.txt", []byte("x"), "text/plain")
	require.NoError(t, err)

	require.NoError(t, storage.Delete(context.Background(), "attachments/space/a.txt"))
	require.NoError(t, storage.Delete(context.Background(), "attachments/space/a.txt"))
}

func TestAKeyOutsideTheAttachmentsIsRefused(t *testing.T) {
	storage := newLocalStorage(t)
	beside := filepath.Join(storage.BasePath, "server.db")
	require.NoError(t, os.WriteFile(beside, []byte("database"), 0o600))
	for _, key := range []string{
		"../escape.txt", "attachments/../../escape.txt", "/etc/passwd", "", ".",
		"server.db", "attachments/../server.db", "attachments/space/../../server.db",
		"x/../server.db", "./server.db", "households/h.db", "attachments", "attachments/server.db",
		"attachments//server.db", "attachments/space/", "attachments/space/..", `attachments/space/..\..\server.db`,
	} {
		_, err := storage.Upload(context.Background(), key, []byte("x"), "text/plain")
		require.ErrorIs(t, err, ErrDocumentKey, "upload accepted %q", key)

		_, err = storage.Download(context.Background(), key)
		require.ErrorIs(t, err, ErrDocumentKey, "download accepted %q", key)

		require.ErrorIs(t, storage.Delete(context.Background(), key), ErrDocumentKey,
			"delete accepted %q", key)
	}
	data, err := os.ReadFile(beside)
	require.NoError(t, err)
	require.Equal(t, "database", string(data))
}

func TestADocumentImportedWithoutItsFileHasNone(t *testing.T) {
	storage := newLocalStorage(t)
	beside := filepath.Join(storage.BasePath, "server.db")
	require.NoError(t, os.WriteFile(beside, []byte("database"), 0o600))
	// The second is the form an earlier version stored.
	for _, key := range []string{SimplifiDocumentKey("x/../server.db"), "simplifi-import:x/../server.db"} {
		_, err := storage.Download(context.Background(), key)
		require.ErrorIs(t, err, ErrFileNotFound)
		require.NoError(t, storage.Delete(context.Background(), key))
		_, err = storage.Upload(context.Background(), key, []byte("x"), "text/plain")
		require.ErrorIs(t, err, ErrDocumentKey)
	}
	require.FileExists(t, beside)
}

func TestLocalFilesAreStreamedThroughTheAPIRatherThanLinkedTo(t *testing.T) {
	storage := newLocalStorage(t)
	require.Equal(t, "local", storage.Name())
	require.Empty(t, storage.URL("attachments/space/a.txt"))
}
