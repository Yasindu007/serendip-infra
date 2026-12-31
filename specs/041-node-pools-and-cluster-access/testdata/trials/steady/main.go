// Command steady is both sides of T001's trials: an ordinary app that takes a while to start and just dies when
// told to stop, and a caller that sends 20 requests a second and counts what failed.
package main

import (
	"cmp"
	"context"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"net/http/httptrace"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

func main() {
	if len(os.Args) == 4 && os.Args[1] == "call" {
		call(os.Args[2], os.Args[3])
		return
	}
	start, _ := time.ParseDuration(os.Getenv("START"))
	time.Sleep(start)
	host := os.Getenv("NODE")
	http.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) {
		time.Sleep(200 * time.Millisecond)
		fmt.Fprint(w, host)
	})
	fmt.Println(http.ListenAndServe(":8080", nil))
}

// call sends 20 a second for the time given: ten on a new connection each, ten on kept ones.
func call(url, long string) {
	d, err := time.ParseDuration(long)
	if err != nil {
		panic(err)
	}
	// DIAL sends every connection to one address, whatever the name says: to try each step of the way in.
	dial := func(ctx context.Context, network, addr string) (net.Conn, error) {
		return new(net.Dialer).DialContext(ctx, network, cmp.Or(os.Getenv("DIAL"), addr))
	}
	fresh := &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{DialContext: dial, DisableKeepAlives: true}}
	kept := &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{DialContext: dial, MaxIdleConnsPerHost: 20}}
	if os.Getenv("DIAL") != "" {
		kept = fresh
	}
	var mu sync.Mutex
	var wg sync.WaitGroup
	by, fails := map[string]int{}, map[string]int{}
	n, slowest := 0, time.Duration(0)
	began, when := time.Now(), []string{}
	ctx, cancel := context.WithTimeout(context.Background(), d)
	defer cancel()
	ctx0 := context.Background()
	t := time.NewTicker(50 * time.Millisecond)
	for ctx.Err() == nil {
		<-t.C
		n++
		c, name := fresh, "new"
		if n%2 == 0 {
			c, name = kept, "kept"
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			at := time.Now()
			// POST: Go quietly tries a failed GET again on a kept connection, and a browser's form wouldn't.
			got, far := http.NewRequest("POST", url, nil)
			if far != nil {
				panic(far)
			}
			// How far it got, to tell a gateway that isn't reached from an app that doesn't answer.
			var stage atomic.Value
			stage.Store("not connected")
			note := func(s string) { stage.Store(s) }
			got = got.WithContext(httptrace.WithClientTrace(ctx0, &httptrace.ClientTrace{
				ConnectDone: func(_, _ string, err error) {
					if err == nil {
						note("connected, no TLS")
					}
				},
				GotConn:              func(httptrace.GotConnInfo) { note("connected, not sent") },
				WroteRequest:         func(httptrace.WroteRequestInfo) { note("sent, no answer") },
				GotFirstResponseByte: func() { note("answer began") },
			}))
			r, err := c.Do(got)
			var body []byte
			if err == nil {
				body, err = io.ReadAll(r.Body)
				r.Body.Close()
				if err == nil && r.StatusCode != 200 {
					err = fmt.Errorf("status %s", strconv.Itoa(r.StatusCode))
				}
			}
			mu.Lock()
			defer mu.Unlock()
			slowest = max(slowest, time.Since(at))
			if err != nil {
				fails[name]++
				when = append(when, fmt.Sprintf("%.1f %s, %s: %s", at.Sub(began).Seconds(), name, stage.Load(), short(err)))
				return
			}
			by[string(body)]++
		}()
	}
	wg.Wait()
	fmt.Printf("%d requests, %d failed (new connection %d, kept %d), slowest %d ms;", n, fails["new"]+fails["kept"], fails["new"], fails["kept"], slowest.Milliseconds())
	for _, k := range slices.Sorted(maps.Keys(by)) {
		fmt.Printf(" %s %d", k, by[k])
	}
	fmt.Println()
	if len(when) > 0 {
		slices.SortFunc(when, func(a, b string) int { return cmp.Compare(num(a), num(b)) })
		fmt.Printf("  began %s; failures, seconds after the start: first %s, last %s\n", began.UTC().Format("15:04:05.0"), when[0], when[len(when)-1])
		if len(when) <= 20 {
			fmt.Println("  " + strings.Join(when, "\n  "))
		}
	}
}

func num(s string) float64 {
	f, _ := strconv.ParseFloat(strings.Fields(s)[0], 64)
	return f
}

func short(err error) string {
	s := err.Error()
	return s[max(0, len(s)-40):]
}
