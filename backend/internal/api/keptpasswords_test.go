package api

import (
	"net/http"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/CornHead764/agentifi/backend/internal/domain"
	"github.com/CornHead764/agentifi/backend/internal/provider"
	"github.com/CornHead764/agentifi/backend/internal/store"
)

// A kept password belongs to the server it was typed for. Any member who can
// write may edit a connection, so moving one forgets the password with it.

func TestAMailboxMovedToAnotherServerOrLoginForgetsItsPassword(t *testing.T) {
	for field, value := range map[string]any{
		"host": "imap.elsewhere.invalid", "port": 1993, "username": "someone@example.invalid",
	} {
		t.Run(field, func(t *testing.T) {
			l := buildLedger(t)
			var opened []store.EmailConnection
			useFakeMailbox(t, &fakeMailbox{})
			inner := openMailbox
			openMailbox = func(one store.EmailConnection, secret string) (provider.Mailbox, error) {
				opened = append(opened, one)
				return inner(one, secret)
			}
			id := connectedMailbox(t, l.alex)
			opened = nil

			moved := l.alex.patch("/email/connections/"+id, map[string]any{field: value}).
				requireStatus(http.StatusOK).json()
			require.Equal(t, false, moved["connected"])
			l.alex.post("/email/connections/"+id+"/poll", nil)
			require.Empty(t, opened, "the kept password went to the new address")
		})
	}
}

func TestAnOffice365SignInIsForgottenWhenItsMailboxChanges(t *testing.T) {
	for field, value := range map[string]any{
		"address": "someone@example.invalid", "client_id": "another-app", "tenant": "another-tenant",
	} {
		t.Run(field, func(t *testing.T) {
			l := buildLedger(t)
			id := newMailboxConnection(l.alex, map[string]any{
				"kind": "graph", "client_id": "app", "tenant": "tenant", "host": "",
			})["id"].(string)
			sealed, err := sealedStore(l.env)
			require.NoError(t, err)
			require.NoError(t, sealed.SaveEmailSecret(
				t.Context(), store.SpaceIDOf(l.id("space")), uuid.MustParse(id), "invented-token"))
			kept := l.alex.patch("/email/connections/"+id, map[string]any{"label": "renamed"}).
				requireStatus(http.StatusOK).json()
			require.Equal(t, true, kept["connected"])
			moved := l.alex.patch("/email/connections/"+id, map[string]any{field: value}).
				requireStatus(http.StatusOK).json()
			require.Equal(t, false, moved["connected"])
		})
	}
}

func TestAMailboxEditedInPlaceKeepsItsPassword(t *testing.T) {
	l := buildLedger(t)
	useFakeMailbox(t, &fakeMailbox{})
	id := connectedMailbox(t, l.alex)
	for _, body := range []map[string]any{
		{"label": "renamed"}, {"folder": "Bills"}, {"enabled": false},
		{"host": "imap.example.invalid", "port": 993, "username": "bills@example.invalid"},
	} {
		kept := l.alex.patch("/email/connections/"+id, body).requireStatus(http.StatusOK).json()
		require.Equal(t, true, kept["connected"], "%v", body)
	}
}

func TestABillConnectionMovedToAnotherSiteForgetsItsPassword(t *testing.T) {
	l := buildLedger(t)
	agent := newFakeBillsAgent(t)
	alex := billsClient(l, agent)
	id := newBillConnection(alex, map[string]any{
		"biller": string(domain.BillerMyChart), "site": "https://portal.example.org/Portal",
	})["id"].(string)
	signInConnection(t, alex, id, typedSignIn())
	same := alex.patch("/bills/connections/"+id,
		map[string]any{"label": "Renamed", "site": "https://portal.example.org/Portal"}).
		requireStatus(http.StatusOK).json()
	require.Equal(t, "stored", same["credential_source"])
	pulls := len(agent.credentials)

	moved := alex.patch("/bills/connections/"+id,
		map[string]any{"site": "https://portal.elsewhere.example/Portal"}).
		requireStatus(http.StatusOK).json()
	require.Equal(t, "session", moved["credential_source"])
	require.Equal(t, false, moved["connected"])
	stopped := alex.post("/bills/connections/"+id+"/pull", nil).requireStatus(http.StatusOK).json()
	require.Equal(t, "needs_sign_in", stopped["status"])
	require.Len(t, agent.credentials, pulls, "the kept password went to the new site")
}

func TestASignInThatLandsAfterItsConnectionMovedKeepsNothing(t *testing.T) {
	l := buildLedger(t)
	agent := newFakeBillsAgent(t)
	alex := billsClient(l, agent)
	id := newBillConnection(alex, map[string]any{
		"biller": string(domain.BillerMyChart), "site": "https://portal.example.org/Portal",
	})["id"].(string)
	alex.post("/bills/connections/"+id+"/sign-in", typedSignIn()).requireStatus(http.StatusOK)
	alex.post("/bills/connections/"+id+"/sign-in/c1/answer", map[string]any{"code": "314159"}).
		requireStatus(http.StatusOK)
	alex.patch("/bills/connections/"+id,
		map[string]any{"site": "https://portal.elsewhere.example/Portal"}).requireStatus(http.StatusOK)

	alex.post("/bills/connections/"+id+"/sign-in/c1/complete", nil).requireStatus(http.StatusConflict)
	after := alex.get("/bills/connections/" + id).requireStatus(http.StatusOK).json()
	require.Equal(t, "session", after["credential_source"])
	require.Equal(t, false, after["connected"])
	require.Empty(t, agent.credentials)
}
