package api

import (
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/CornHead764/agentifi/backend/internal/provider"
)

func TestAHeldMailPostsItsTransactionOnlyWhenAPersonAcceptsIt(t *testing.T) {
	l := buildLedger(t)
	alex := frozenClient(l, "alex")
	server := &fakeMailbox{}
	useFakeMailbox(t, server)
	mailbox := connectedMailbox(t, alex)
	alex.post("/email/rules", lunchRuleBody(l, nil)).requireStatus(http.StatusCreated)
	lunch := lunchMailMessage("<l1@mail.example.invalid>", time.Date(2026, time.September, 20, 12, 0, 0, 0, time.UTC))
	lunch.SenderDoubt = "its mail service left no check of the sender"
	server.messages = []provider.MailMessage{lunch}

	polled := alex.post("/email/connections/"+mailbox+"/poll", nil).requireStatus(http.StatusOK).json()
	require.EqualValues(t, 1, polled["held"])
	require.EqualValues(t, 0, polled["rules"])
	require.Empty(t, septemberRows(alex))

	row := alex.get("/email/messages").requireStatus(http.StatusOK).list()[0]
	require.Equal(t, "held", row["outcome"])
	accept := "/email/connections/" + mailbox + "/messages/" + row["id"].(string) + "/accept"
	accepted := alex.post(accept, nil).requireStatus(http.StatusOK).json()
	require.Equal(t, "rule", accepted["outcome"])
	require.Len(t, septemberRows(alex), 1)
	alex.post(accept, nil).requireStatus(http.StatusConflict)
	require.Len(t, septemberRows(alex), 1)
}

func TestTheAssistantCannotVouchForAMail(t *testing.T) {
	t.Parallel()
	const accept = "/email/connections/8c6b1f33-0000-4000-8000-000000000001/messages/" +
		"8c6b1f33-0000-4000-8000-000000000002/accept"
	require.ErrorContains(t, refuseDeniedPath(accept), "/settings/email")
	for _, route := range dispatchableRoutes() {
		require.NotContains(t, route.Path(), "/messages/{message_id}/accept")
	}
}
