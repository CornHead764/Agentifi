package service

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/CornHead764/agentifi/backend/internal/provider"
	"github.com/CornHead764/agentifi/backend/internal/store"
)

func TestAPasswordCheckedAgainstOneServerIsNotKeptForAnother(t *testing.T) {
	fixture := newMailFixture(t)
	require.NoError(t, fixture.mailbox.store.ClearEmailSecret(t.Context(), fixture.space, fixture.connection.ID))
	// The connection moves while the server is still checking the password.
	fixture.mailbox.Open = func(one store.EmailConnection, _ string) (provider.Mailbox, error) {
		one.Host = "imap.elsewhere.invalid"
		return &stubMailbox{}, fixture.mailbox.store.UpdateEmailConnection(t.Context(), fixture.space, &one)
	}
	err := fixture.mailbox.SetIMAPPassword(t.Context(), fixture.space, fixture.connection.ID, "abcd efgh ijkl mnop")
	require.ErrorIs(t, err, ErrConnectionMoved)
	after, err := fixture.mailbox.store.GetEmailConnection(t.Context(), fixture.space, fixture.connection.ID)
	require.NoError(t, err)
	require.False(t, after.HasSecret)
}
