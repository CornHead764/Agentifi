package api

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/CornHead764/agentifi/backend/internal/store"
)

// A document's storage key says where its bytes are, under a folder that also
// holds the databases. Neither an imported file nor a row already stored may
// name anything outside the attachments.

// dataFile puts a file beside the attachments, where server.db lives.
func dataFile(t *testing.T, env *Env, name string) string {
	t.Helper()
	path := filepath.Join(env.Cfg.DataDir, name)
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
	require.NoError(t, os.WriteFile(path, []byte("not a document"), 0o600))
	return path
}

func TestAnImportedDocumentCannotNameAFileOnTheServer(t *testing.T) {
	t.Parallel()
	h := newEmptyHousehold(t)
	target := dataFile(t, h.env, "beside.db")
	owner := h.as(t, store.RoleOwner)
	export := strings.ReplaceAll(inventedExport(t), `"d1"`, `"x/../beside.db"`)
	require.NotEqual(t, inventedExport(t), export)

	id := previewOf(owner, export)["id"].(string)
	owner.post("/simplifi-import/"+id+"/start", nil).requireStatus(http.StatusAccepted)
	require.Equal(t, "done", finished(owner, id)["state"])

	var attached []map[string]any
	rows := owner.get("/transactions").requireStatus(http.StatusOK).json()["items"].([]any)
	for _, row := range rows {
		attached = append(attached, owner.get("/documents?transaction_id="+fmt.Sprint(row.(map[string]any)["id"])).
			requireStatus(http.StatusOK).list()...)
	}
	require.Len(t, attached, 1)
	document := fmt.Sprint(attached[0]["id"])
	owner.get("/documents/" + document + "/content").requireStatus(http.StatusNotFound)
	owner.del("/attachments/" + document).requireStatus(http.StatusNoContent)
	require.FileExists(t, target)
}

func TestAStoredKeyOutsideTheAttachmentsIsNeitherReadNorDeleted(t *testing.T) {
	t.Parallel()
	for _, key := range []string{
		"simplifi-import:x/../beside.db", "beside.db", "attachments/../beside.db",
	} {
		t.Run(key, func(t *testing.T) {
			t.Parallel()
			l := buildLedger(t)
			target := dataFile(t, l.env, "beside.db")
			document := &store.Document{
				ID: uuid.New(), ContentType: "application/pdf", Filename: "receipt.pdf",
				StorageKey: key, Source: store.DocumentSourceUpload,
			}
			document.ContentSHA256 = store.UnhashedDocumentHash(document.ID)
			space := store.SpaceIDOf(l.id("space"))
			require.NoError(t, l.env.DB.CreateDocument(t.Context(), space, document))
			require.NoError(t, l.env.DB.LinkDocument(t.Context(), space, store.DocumentLink{
				DocumentID: document.ID, SpaceID: space, Kind: store.DocumentLinkTransaction,
				TargetID: l.id("july"), Role: store.DocumentRoleAttachment,
			}))

			content := l.alex.get("/documents/" + document.ID.String() + "/content")
			require.NotEqual(t, http.StatusOK, content.Code)
			require.NotContains(t, content.Body.String(), "not a document")
			l.alex.del("/attachments/" + document.ID.String()).requireStatus(http.StatusNoContent)
			require.FileExists(t, target)
		})
	}
}
