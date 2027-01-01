package main

import (
	"bytes"
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/serendip-infra/serendip-infra/api"
	"github.com/serendip-infra/serendip-infra/core/reconcile"
	"github.com/serendip-infra/serendip-infra/core/resource"
	"github.com/serendip-infra/serendip-infra/core/store"
	"github.com/serendip-infra/serendip-infra/core/store/sqlite"
)

// Spec 041 T007: pools through the CLI, and a machine's move to one.
func TestNodePoolCommands(t *testing.T) {
	w := newWorldWith(t, nil, api.WithNodeCluster(api.NodeCluster{HeldVolumes: func(context.Context, string) ([]reconcile.VolumeRef, error) { return nil, nil }}))
	owner := map[string]string{"SERENDIP_TOKEN": "at-1"}
	stores := sqlite.NewNodeStores(w.db, nil)
	n, err := stores.Nodes.Create(context.Background(), resource.Node{Metadata: resource.Metadata{Name: "box-2"},
		Spec: resource.NodeSpec{Role: resource.NodeRoleWorker, Address: "192.168.1.23"}, Status: resource.NodeStatus{Phase: resource.NodeJoined}})
	if err != nil {
		t.Fatal(err)
	}
	node := n.Metadata.ID
	ok := func(args ...string) string {
		t.Helper()
		r := w.cli(owner, "", args...)
		if r.code != exitOK {
			t.Fatalf("%v: %d %s %s", args, r.code, r.stdout, r.stderr)
		}
		return r.stdout
	}
	if out := ok("node", "pool", "list"); !strings.Contains(out, "0 of 0 machines on, may borrow the platform pool's") {
		t.Errorf("list: %s", out)
	}
	ok("node", "pool", "create", "--resource", `{"metadata":{"name":"gpu"}}`)
	pools, err := stores.Pools.List(context.Background(), store.ListOptions{})
	if err != nil {
		t.Fatal(err)
	}
	gpu := ""
	for _, p := range pools {
		if p.Metadata.Name == "gpu" {
			gpu = p.Metadata.ID
		}
	}
	ok("node", "pool", "update", gpu, "--borrows", "true")
	ok("node", "pool", "update", resource.PoolApps, "--borrows", "false")
	for id, want := range map[string]bool{gpu: true, resource.PoolApps: false} {
		if p, err := stores.Pools.Get(context.Background(), id); err != nil || p.Spec.Borrows != want || p.Spec.Role != resource.PoolRoleApps {
			t.Errorf("%s: %+v %v", id, p.Spec, err)
		}
	}
	if r := w.cli(owner, "", "node", "pool", "update", resource.PoolPlatform, "--borrows", "true"); r.code == exitOK {
		t.Error("the platform pool borrows")
	}

	// An Owner's assistant asks; only a person's answer moves the machine.
	w.signIn(t)
	r, got := w.session(t, nil, nil,
		`{"jsonrpc":"2.0","id":1,"method":"server/discover","params":{`+meta+`}}`,
		call(2, "resources_list", `{"kind":"nodepools"}`),
		call(3, "approvals_request", fmt.Sprintf(`{"verb":"movePool","kind":"Node","id":%q,"pool":%q,"reason":"more room"}`, node, gpu)),
		call(4, "nodepools_update", fmt.Sprintf(`{"id":%q,"resource":{}}`, gpu)),
	)
	if r.code != exitOK || len(got) != 4 {
		t.Fatalf("serendip mcp: %d %v %s", r.code, got, r.stderr)
	}
	if text, isErr := toolText(t, got[2]); isErr || !strings.Contains(text, "pool-platform") {
		t.Errorf("reading pools: %v %s", isErr, text)
	}
	if text, isErr := toolText(t, got[3]); isErr || !strings.Contains(text, `"Pending"`) {
		t.Errorf("asking for a move: %v %s", isErr, text)
	}
	if got[4]["error"] == nil {
		t.Errorf("there's a tool that changes a pool: %v", got[4])
	}
	if now, err := stores.Nodes.Get(context.Background(), node); err != nil || now.Spec.Pool != "" {
		t.Errorf("the machine is in %q (%v)", now.Spec.Pool, err)
	}
	// The same from the person is decided at once.
	if out := ok("node", "move-pool", node, "--pool", resource.PoolPlatform, "--json"); !strings.Contains(out, `"phase": "Approved"`) {
		t.Errorf("an Owner's move: %s", out)
	}
}

func TestDescribeNodePool(t *testing.T) {
	_, name, got := describe(map[string]any{"metadata": map[string]any{"id": "pool-apps", "name": "apps", "kind": "NodePool"}, "spec": map[string]any{"role": "apps", "borrows": true},
		"status": map[string]any{"machines": 2, "lenders": []any{"n1"}, "waiting": []any{map[string]any{"name": "a/b"}}, "waits": "no machine\x1b is on"}})
	if want := "0 of 2 machines on, may borrow the platform pool's, borrows 1 now, 1 waiting, no machine is on"; name != "apps" || got != want {
		t.Errorf("%q, want %q", got, want)
	}
}

// What a failure does is read as sentences, without --json.
func TestPrintFailureText(t *testing.T) {
	for name, tt := range map[string]struct{ body, want string }{
		"an app":              {`{"deployment":"d1","copies":2,"ifAMachineFails":{"outcome":"goesOn","text":"It goes on."}}`, "If a machine it runs on fails: It goes on.\n"},
		"an app in trouble":   {`{"deployment":"d1","ifAMachineFails":{"text":"It stops."},"now":{"down":true,"text":"box is off."}}`, "Now: box is off.\nIf a machine it runs on fails: It stops.\n"},
		"a machine":           {`{"text":"2 apps.","apps":[{"deployment":"d1","text":"It stops."}],"otherApps":1,"unknown":["platform services"]}`, "2 apps.\n  Deployment d1: It stops.\n  Apps here that you may not read: 1\nCouldn't be read, so not counted: platform services\n"},
		"an Environment":      {`{"copies":2,"text":"Two.","background":1,"backgroundText":"One.","filesText":"One, files."}`, "An app open to the outside: Two.\nA background app: One.\nAn app with a volume: One, files.\n"},
		"something else":      {`{"title":"odd"}`, "{\n  \"title\": \"odd\"\n}\n"},
		"a control character": {`{"text":"a\u001b[31mb"}`, "a[31mb\n"},
	} {
		var out bytes.Buffer
		if printFailureText([]byte(tt.body), &out); out.String() != tt.want {
			t.Errorf("%s: %q, want %q", name, out.String(), tt.want)
		}
	}
}
