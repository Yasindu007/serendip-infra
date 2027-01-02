package kubernetes

import (
	"context"
	"encoding/json"
	"log"
	"net/http"
	"net/http/httputil"
	"slices"
	"time"

	"github.com/serendip-infra/serendip-infra/core/clusteraccess"
	"github.com/serendip-infra/serendip-infra/core/reconcile"
)

var _ clusteraccess.Gate = (*Provider)(nil)

// guardedFor is how long an answer that the rules hold is good for: a
// change asks about it, and reading them all is some twenty requests.
const guardedFor = 10 * time.Second

// rulesSettle is how long the API server may take to go by rules that were
// just written. Seen: 1 to 3 seconds.
const rulesSettle = 10 * time.Second

// unsettled has kubectl only read for a moment: the rules were written now,
// or were seen missing.
func (p *Provider) unsettled() {
	p.guard.Lock()
	defer p.guard.Unlock()
	p.guardedAt, p.settledAt = time.Time{}, time.Now().Add(rulesSettle)
}

// Guarded implements clusteraccess.Gate.
func (p *Provider) Guarded(ctx context.Context) error {
	p.guard.Lock()
	defer p.guard.Unlock()
	if time.Since(p.guardedAt) < guardedFor {
		return nil
	}
	state, err := p.AccessRules(ctx)
	if err != nil {
		return err
	}
	if state != reconcile.RulesInPlace {
		p.settledAt = time.Now().Add(rulesSettle)
		return refuse("the cluster doesn't hold all the rules for kubectl (%s), so it only reads until Serendip has put them back", state)
	}
	if time.Now().Before(p.settledAt) {
		return refuse("the cluster's rules for kubectl were just put back, and take a few seconds to hold. Try again in a moment")
	}
	p.guardedAt = time.Now()
	return nil
}

// passedHeaders are the only ones of a person's tool that are passed on.
// Who it is isn't among them, whatever the header is called.
var passedHeaders = []string{"Accept", "Accept-Encoding", "Content-Type", "Content-Length", "User-Agent", "Connection", "Upgrade",
	"X-Stream-Protocol-Version", "Sec-Websocket-Key", "Sec-Websocket-Version", "Sec-Websocket-Protocol", "Sec-Websocket-Extensions"}

// Forward implements clusteraccess.Gate.
func (p *Provider) Forward(w http.ResponseWriter, r *http.Request, path, person string, req clusteraccess.Request) {
	base, transport, token, err := p.client.Proxied()
	if err != nil {
		log.Printf("compute: kubectl: %v", err)
		ClusterStatus(w, http.StatusInternalServerError, "InternalError", "Serendip doesn't know where the cluster is")
		return
	}
	proxy := httputil.ReverseProxy{
		FlushInterval: -1, // a watch and a log are shown as they come
		Transport:     transport,
		ErrorLog:      log.New(quiet{}, "", 0),
		Rewrite: func(pr *httputil.ProxyRequest) {
			query := pr.In.URL.Query()
			pr.Out.URL.Scheme, pr.Out.URL.Host, pr.Out.Host = base.Scheme, base.Host, ""
			pr.Out.URL.Path, pr.Out.URL.RawPath = path, ""
			pr.Out.URL.RawQuery = query.Encode()
			for h := range pr.Out.Header {
				if !slices.Contains(passedHeaders, http.CanonicalHeaderKey(h)) {
					pr.Out.Header.Del(h)
				}
			}
			if token != "" {
				pr.Out.Header.Set("Authorization", "Bearer "+token)
			}
			pr.Out.Header.Set("Impersonate-User", PersonPrefix+person)
			pr.Out.Header.Set("Impersonate-Group", accessGroup(req.Need))
		},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			if r.Context().Err() == nil {
				log.Printf("compute: kubectl: %s %s: %v", r.Method, path, err)
				ClusterStatus(w, http.StatusBadGateway, "ServiceUnavailable", "the cluster didn't answer")
			}
		},
	}
	proxy.ServeHTTP(w, r)
}

// quiet drops the proxy's own lines: it says so for every stream that ends.
type quiet struct{}

func (quiet) Write(b []byte) (int, error) { return len(b), nil }

// ClusterStatus writes an error the way the API server does, which is the
// only way kubectl shows its words.
func ClusterStatus(w http.ResponseWriter, code int, reason, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]any{"kind": "Status", "apiVersion": "v1", "metadata": map[string]any{}, "status": "Failure",
		"message": message, "reason": reason, "code": code})
}
