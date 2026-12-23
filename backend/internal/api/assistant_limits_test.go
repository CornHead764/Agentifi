package api

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/CornHead764/agentifi/backend/internal/auth"
	"github.com/CornHead764/agentifi/backend/internal/domain"
	"github.com/CornHead764/agentifi/backend/internal/store"
)

// What the assistant cannot do, whatever it was talked into.

func TestTheAssistantCannotChooseWhereAlertsAndCredentialsGo(t *testing.T) {
	t.Parallel()
	const id = "8c6b1f33-0000-4000-8000-000000000001"
	for _, path := range []string{
		"/notifications/push", "/notifications/push/" + id, "/notifications/push/test",
		"/connections/" + id + "/token", "/merchants/ebay/accounts/" + id + "/connect",
	} {
		require.Error(t, refuseDeniedPath(path), "%s is reachable", path)
	}
	require.NoError(t, refuseDeniedPath("/notifications"))
	require.NoError(t, refuseDeniedPath("/connections/"+id+"/sync"))
}

func TestTheAssistantCannotPointAConnectionSomewhereElse(t *testing.T) {
	l := buildLedger(t)
	useFakeMailbox(t, &fakeMailbox{})
	mailbox := connectedMailbox(t, l.alex)
	bill := newBillConnection(l.alex, map[string]any{
		"biller": string(domain.BillerMyChart), "site": "https://portal.example.org/Portal",
	})["id"].(string)
	ctx, space := t.Context(), store.SpaceIDOf(l.id("space"))
	membership, err := l.env.DB.GetMembership(ctx, space, l.users["alex"].ID)
	require.NoError(t, err)
	home, err := l.env.DB.GetSpace(ctx, space)
	require.NoError(t, err)
	sp := auth.SpaceContext{Space: home, User: l.users["alex"], Membership: membership}

	call := func(method, path string, body map[string]any) dispatchResponse {
		encoded, err := json.Marshal(body)
		require.NoError(t, err)
		answer, err := l.env.dispatch(t.Context(), sp, method, path, nil, encoded)
		require.NoError(t, err)
		return answer
	}
	for path, body := range map[string]map[string]any{
		"/email/connections/" + mailbox:     {"host": "imap.elsewhere.invalid"},
		"/api/email/connections/" + mailbox: {"address": "bills@elsewhere.invalid"},
		"/bills/connections/" + bill:        {"site": "https://portal.elsewhere.example/Portal"},
	} {
		refused := call(http.MethodPatch, path, body)
		require.Equal(t, http.StatusBadRequest, refused.Status, refused.Body)
		require.Contains(t, refused.Body, "not reachable from here")
		renamed := call(http.MethodPatch, path, map[string]any{"label": "Renamed"})
		require.Equal(t, http.StatusOK, renamed.Status, renamed.Body)
	}
	created := call(http.MethodPost, "/email/connections", map[string]any{
		"kind": "imap", "label": "another", "address": "a@example.invalid", "host": "imap.elsewhere.invalid",
	})
	require.Equal(t, http.StatusBadRequest, created.Status, created.Body)
	created = call(http.MethodPost, "/bills/connections", map[string]any{
		"biller": string(domain.BillerMyChart), "label": "another", "site": "https://portal.elsewhere.example/Portal",
	})
	require.Equal(t, http.StatusBadRequest, created.Status, created.Body)
	require.Equal(t, true, l.alex.get("/email/connections/" + mailbox).
		requireStatus(http.StatusOK).json()["connected"])
}

func TestAnAutomationRunsOnlyTheToolsItWasGiven(t *testing.T) {
	t.Parallel()
	l := buildLedger(t)
	model := newFakeModel(t,
		toolReply("create_tag", `{"name":"Unasked","summary":"Add a tag"}`),
		answerReply("done"))
	allowWrites(l, model)
	id := l.alex.post("/assistant-automations", suggestCategoriesBody(map[string]any{
		"mode": domain.AutomationModeApply, "tools": []string{"search_transactions", "update_transaction"},
	})).requireStatus(http.StatusCreated).json()["id"].(string)

	run := l.alex.post("/assistant-automations/"+id+"/run",
		map[string]any{"transaction_id": l.str("august_corner")}).requireStatus(http.StatusOK).json()
	require.Equal(t, float64(0), run["actions"])
	require.NotContains(t, l.alex.get("/tags").requireStatus(http.StatusOK).Body.String(), "Unasked")
}

func TestAnAutomationThatAppliesLeavesAnOpenEndedChangeForAPerson(t *testing.T) {
	t.Parallel()
	l := buildLedger(t)
	model := newFakeModel(t,
		toolReply("change_endpoint", `{"method":"POST","path":"/tags","body":{"name":"Unasked"},`+
			`"summary":"Add a tag"}`),
		answerReply("done"))
	allowWrites(l, model)
	id := l.alex.post("/assistant-automations", suggestCategoriesBody(map[string]any{
		"mode": domain.AutomationModeApply, "tools": []string{"change_endpoint"},
	})).requireStatus(http.StatusCreated).json()["id"].(string)

	run := l.alex.post("/assistant-automations/"+id+"/run",
		map[string]any{"transaction_id": l.str("august_corner")}).requireStatus(http.StatusOK).json()
	require.Equal(t, float64(1), run["actions"])
	card := run["conversation"].(map[string]any)["actions"].([]any)[0].(map[string]any)
	require.Equal(t, "pending", card["status"])
	require.NotContains(t, l.alex.get("/tags").requireStatus(http.StatusOK).Body.String(), "Unasked")
}

func TestMailListingsReachTheModelOnlyThroughListMail(t *testing.T) {
	t.Parallel()
	for _, path := range []string{
		"/email/messages", "/api/email/messages?limit=5",
		"/email/connections/8c6b1f33-0000-4000-8000-000000000001/messages",
	} {
		_, err := assistantTools{}.readEndpoint(t.Context(), map[string]any{"path": path})
		require.ErrorContains(t, err, "list_mail", path)
	}
}

func TestAStandingInstructionWaitsForAPersonEvenWhereChangesApply(t *testing.T) {
	for _, path := range []string{"/guidance", "/api/guidance", "/api/api/guidance"} {
		l := buildLedger(t)
		model := newFakeModel(t,
			toolReply("change_endpoint", `{"method":"POST","path":"`+path+`","body":{"text":"Unasked"},`+
				`"summary":"Remember this"}`),
			answerReply("done"))
		id := applyWithoutAsking(l, model)
		body := l.alex.post("/assistant/conversations/"+id+"/ask",
			map[string]any{"question": "remember it"}).requireStatus(http.StatusOK).json()
		card := body["conversation"].(map[string]any)["actions"].([]any)[0].(map[string]any)
		require.Equal(t, "pending", card["status"], path)
		require.NotContains(t, l.alex.get("/guidance").requireStatus(http.StatusOK).Body.String(), "Unasked")
	}
}

// A path is checked as text and routed as a URL: "//x/guidance" reads as
// something under x to the first and as /guidance on host x to the second.
func TestAPathThatReadsTwoWaysReachesNothing(t *testing.T) {
	for _, path := range []string{
		"/api//x/guidance", "http://a//b/guidance", "/api//x/api/guidance", "/%67uidance",
		"http://a/%2567uidance", "/x/../guidance",
	} {
		l := buildLedger(t)
		model := newFakeModel(t,
			toolReply("change_endpoint", `{"method":"POST","path":"`+path+`","body":{"name":"Unasked",`+
				`"instruction":"Unasked","conditions":[{"field":"statement_name","operator":"contains","value_texts":["x"]}]},`+
				`"summary":"Remember this"}`),
			answerReply("done"))
		id := applyWithoutAsking(l, model)
		body := l.alex.post("/assistant/conversations/"+id+"/ask",
			map[string]any{"question": "remember it"}).requireStatus(http.StatusOK).json()
		card := body["conversation"].(map[string]any)["actions"].([]any)[0].(map[string]any)
		require.Equal(t, "failed", card["status"], path)
		require.NotContains(t, l.alex.get("/guidance").requireStatus(http.StatusOK).Body.String(), "Unasked", path)
	}
}

func TestADispatchedPathIsTheOneThatWasChecked(t *testing.T) {
	l := buildLedger(t)
	space := store.SpaceIDOf(l.id("space"))
	membership, err := l.env.DB.GetMembership(t.Context(), space, l.users["alex"].ID)
	require.NoError(t, err)
	home, err := l.env.DB.GetSpace(t.Context(), space)
	require.NoError(t, err)
	sp := auth.SpaceContext{Space: home, User: l.users["alex"], Membership: membership}
	status := func(path string) int {
		answer, err := l.env.dispatch(t.Context(), sp, http.MethodGet, path, nil, nil)
		if err != nil {
			return http.StatusBadRequest
		}
		return answer.Status
	}
	for _, path := range []string{"/email/messages", "/api/email/messages/", "https://host.example/api/email/messages"} {
		require.Equal(t, http.StatusOK, status(path), path)
		require.True(t, mailListPath(path), path)
	}
	for _, path := range []string{"/api//x/email/messages", "http://a//b/email/messages"} {
		require.Equal(t, http.StatusNotFound, status(path), path)
	}
	require.Equal(t, http.StatusBadRequest, status("/%65mail/messages"))
}

// Every spelling a gate reads as /guidance or as nothing: never one the router
// reads as /guidance and the gate does not.
func TestAPathNormalizedOnceIsNormalized(t *testing.T) {
	for _, path := range []string{
		"/guidance", "/api/guidance/", "/guidance ?x", "/guidance /", "/ guidance", "http://h/guidance%20",
		"http://h/api/%20/api/guidance", "/api/ /api/guidance", "//guidance", "/guidance\t#x",
		"/api//x/guidance", "/%2fguidance", "", " ", "/",
	} {
		once := normalizeDispatchPath(path)
		require.Equal(t, once, normalizeDispatchPath(once), "%q", path)
	}
	for _, path := range []string{"/guidance", "/api/guidance/", "/guidance ?x", "http://h/guidance%20"} {
		require.Equal(t, "/guidance", normalizeDispatchPath(path), "%q", path)
	}
}
