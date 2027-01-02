package api_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/serendip-infra/serendip-infra/core/identity"
	"github.com/serendip-infra/serendip-infra/core/resource"
)

// An assistant never turns fast recovery on by itself: not by changing an
// app, making one, or agreeing to what it asked for, for an Owner either.
func TestFastRecovery_TakesTheOwner(t *testing.T) {
	people["tok-owner-via"] = identity.Principal{Subject: "sub-owner", Name: "owner", Via: "serendip-mcp"}
	t.Cleanup(func() { delete(people, "tok-owner-via") })
	w := approvalsWorld(t)
	web := w.scope("web")
	path := "/v1/components/" + web.ID
	app := func(recovery string) map[string]any {
		got := w.do("tok-owner", http.MethodGet, path, nil)
		var now resource.Component
		if err := json.Unmarshal(got.Body.Bytes(), &now); err != nil {
			t.Fatal(err)
		}
		return map[string]any{"metadata": map[string]any{"name": "web", "resourceVersion": now.Metadata.ResourceVersion, "ownerRefs": []any{map[string]any{"kind": "Application", "id": w.id["app"]}}},
			"spec": map[string]any{"recovery": recovery}}
	}
	refused := func(what, token, method, at string, body any) {
		t.Helper()
		got := w.do(token, method, at, body)
		if got.Code != http.StatusForbidden || !strings.Contains(got.Body.String(), "fastRecovery") {
			t.Errorf("%s: %d %s", what, got.Code, got.Body)
		}
	}
	refused("an agent changes it", "tok-agent", http.MethodPut, path, app("fast"))
	refused("an Owner's assistant changes it", "tok-owner-via", http.MethodPut, path, app("fast"))
	made := app("fast")
	made["metadata"].(map[string]any)["name"] = "other"
	delete(made["metadata"].(map[string]any), "resourceVersion")
	refused("an agent makes one", "tok-agent", http.MethodPost, "/v1/components", made)

	ask := func(token string, reason string, want int) resource.Approval {
		t.Helper()
		return w.requestApproval(token, map[string]any{"action": map[string]any{"verb": "fastRecovery", "target": map[string]any{"kind": "Component", "id": web.ID}}, "reason": reason}, want)
	}
	ask("tok-agent", "", http.StatusBadRequest)
	a := ask("tok-agent", "it has no timed jobs", http.StatusCreated)
	if a.Status.Phase != resource.ApprovalPending || a.Status.Preview == nil || !strings.Contains(a.Status.Preview.Consequence, "runs twice") {
		t.Fatalf("asked: %+v", a.Status)
	}
	approve := "/v1/approvals/" + a.Metadata.ID + "/approve"
	for who, tok := range map[string]string{"the agent": "tok-agent", "another agent": "tok-agent-bare", "an Owner's assistant": "tok-owner-via", "a Contributor": "tok-contrib", "a Reader": "tok-reader"} {
		if got := w.do(tok, http.MethodPost, approve, nil); got.Code != http.StatusForbidden {
			t.Errorf("%s agreed: %d %s", who, got.Code, got.Body)
		}
	}
	if got := w.do("tok-owner", http.MethodPost, approve, nil); got.Code != http.StatusOK || decodeApproval(t, got.Body.Bytes()).Status.Phase != resource.ApprovalApproved {
		t.Errorf("the Owner agrees: %d %s", got.Code, got.Body)
	}
	var n int
	if err := w.db.QueryRow(`SELECT count(*) FROM audit_log WHERE kind = 'Approval' AND resource_id = ? AND actor = 'person:owner' AND policy_decision LIKE 'allow: %'`, a.Metadata.ID).Scan(&n); err != nil || n == 0 {
		t.Errorf("the decision isn't in Activity: %d %v", n, err)
	}

	// A person who may change the app sets it. Once on, an assistant may
	// write the app's other fields, and turn it off.
	w.expect("tok-contrib", http.MethodPut, path, app("fast"), http.StatusOK)
	w.expect("tok-agent", http.MethodPut, path, app("fast"), http.StatusOK)
	w.expect("tok-agent", http.MethodPut, path, app(""), http.StatusOK)
	refused("an agent turns it on again", "tok-agent", http.MethodPut, path, app("fast"))
}
