// Command proxy is T001's trial of kubectl through Serendip (plan decision 10): it checks a token on each request, passes
// the request on under the person's name, and looks at open streams again every few seconds. Standard library only.
//
//	proxy <kubeconfig of the throwaway cluster> <listen address> <recheck, e.g. 5s>
//
// Tokens are "owner" and "reader". On 127.0.0.1:18645, POST /trial/block?who=owner blocks one, /trial/watch?n=50 opens
// watches, and GET /trial/stats tells memory and open requests.
package main

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"log"
	"math/big"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

func main() {
	raw, err := os.ReadFile(os.Args[1])
	if err != nil {
		log.Fatal(err)
	}
	field := func(name string) string {
		m := regexp.MustCompile(name + `: (\S+)`).FindStringSubmatch(string(raw))
		if m == nil {
			log.Fatalf("no %s", name)
		}
		return m[1]
	}
	dec := func(s string) []byte { b, _ := base64.StdEncoding.DecodeString(s); return b }
	target, _ := url.Parse(field("server"))
	pair, err := tls.X509KeyPair(dec(field("client-certificate-data")), dec(field("client-key-data")))
	if err != nil {
		log.Fatal(err)
	}
	roots := x509.NewCertPool()
	roots.AppendCertsFromPEM(dec(field("certificate-authority-data")))
	recheck, err := time.ParseDuration(os.Args[3])
	if err != nil {
		log.Fatal(err)
	}

	var blocked sync.Map
	var open atomic.Int64
	who := func(r *http.Request) (string, bool) {
		t := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		_, out := blocked.Load(t)
		return t, (t == "owner" || t == "reader") && !out
	}
	refuse := func(w http.ResponseWriter, code int, msg string) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
		_ = json.NewEncoder(w).Encode(map[string]any{"kind": "Status", "apiVersion": "v1", "status": "Failure", "message": msg, "code": code,
			"reason": map[int]string{401: "Unauthorized", 403: "Forbidden"}[code]})
	}
	proxy := &httputil.ReverseProxy{
		FlushInterval: -1,
		// HTTP/1.1 to the API server: an upgraded connection (a shell, a port-forward) needs it.
		Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: roots, Certificates: []tls.Certificate{pair}}, MaxIdleConnsPerHost: 20},
		Rewrite: func(p *httputil.ProxyRequest) {
			p.SetURL(target)
			person, _ := who(p.In)
			for h := range p.Out.Header {
				if strings.HasPrefix(http.CanonicalHeaderKey(h), "Impersonate-") {
					p.Out.Header.Del(h)
				}
			}
			p.Out.Header.Del("Authorization")
			p.Out.Header.Set("Impersonate-User", "serendip:"+person)
			p.Out.Header.Set("Impersonate-Group", "trial:"+person)
		},
	}
	mux, admin := http.NewServeMux(), http.NewServeMux()
	admin.HandleFunc("POST /trial/block", func(_ http.ResponseWriter, r *http.Request) { blocked.Store(r.FormValue("who"), true) })
	admin.HandleFunc("GET /trial/stats", func(w http.ResponseWriter, _ *http.Request) {
		runtime.GC()
		var m runtime.MemStats
		runtime.ReadMemStats(&m)
		fmt.Fprintf(w, "open %d, heap %d KiB, stacks %d KiB, goroutines %d\n", open.Load(), m.HeapInuse/1024, m.StackInuse/1024, runtime.NumGoroutine())
	})
	// Opens n watches through the proxy, so they're counted in its memory; the client's side is a few KiB each.
	admin.HandleFunc("POST /trial/watch", func(_ http.ResponseWriter, r *http.Request) {
		n, _ := strconv.Atoi(r.FormValue("n"))
		client := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}, ForceAttemptHTTP2: false}}
		for range n {
			go func() {
				req, _ := http.NewRequest("GET", "https://"+os.Args[2]+"/api/v1/pods?watch=1", nil)
				req.Header.Set("Authorization", "Bearer owner")
				if res, err := client.Do(req); err == nil {
					_, _ = io.Copy(io.Discard, res.Body)
					_ = res.Body.Close()
				}
			}()
		}
	})
	go func() { log.Fatal(http.ListenAndServe("127.0.0.1:18645", admin)) }()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		person, ok := who(r)
		if !ok {
			refuse(w, 401, "sign in again: this person is blocked or unknown")
			return
		}
		if r.Header.Get("Impersonate-User") != "" {
			refuse(w, 403, "acting as somebody else isn't possible through Serendip")
			return
		}
		log.Printf("%s %s %s %s", person, r.Method, r.URL.Path, r.Header.Get("Upgrade"))
		open.Add(1)
		defer open.Add(-1)
		// Ending the context ends a watch, and ReverseProxy closes both sides of an upgraded connection with it.
		ctx, cancel := context.WithCancel(r.Context())
		defer cancel()
		go func() {
			t := time.NewTicker(recheck)
			defer t.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-t.C:
					if _, ok := who(r); !ok {
						log.Printf("%s blocked: ending %s", person, r.URL.Path)
						cancel()
						return
					}
				}
			}
		}()
		proxy.ServeHTTP(w, r.WithContext(ctx))
	})

	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "trial"}, NotAfter: time.Now().Add(24 * time.Hour),
		IPAddresses: []net.IP{net.IPv4(127, 0, 0, 1)}, IsCA: true, BasicConstraintsValid: true}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		log.Fatal(err)
	}
	ca := base64.StdEncoding.EncodeToString(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
	for _, p := range []string{"owner", "reader"} {
		cfg := fmt.Sprintf("apiVersion: v1\nkind: Config\ncurrent-context: trial\nclusters:\n- name: t\n  cluster: {server: 'https://%s', certificate-authority-data: %s}\nusers:\n- name: u\n  user: {token: %s}\ncontexts:\n- name: trial\n  context: {cluster: t, user: u}\n", os.Args[2], ca, p)
		if err := os.WriteFile(strings.TrimSuffix(os.Args[1], "k.yaml")+p+".yaml", []byte(cfg), 0o600); err != nil {
			log.Fatal(err)
		}
	}
	srv := &http.Server{Addr: os.Args[2], Handler: mux, ReadHeaderTimeout: 10 * time.Second,
		TLSConfig: &tls.Config{MinVersion: tls.VersionTLS12, Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key}}}}
	log.Fatal(srv.ListenAndServeTLS("", ""))
}
