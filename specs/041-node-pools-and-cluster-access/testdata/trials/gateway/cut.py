"""cut.py <kubeconfig> <seconds down> <out>: one machine is cut off the network under four gateway settings at once."""
import json, subprocess, sys, threading, time
kc, down, out = sys.argv[1], int(sys.argv[2]), open(sys.argv[3], "w", encoding="utf-8")
K = ["kubectl", "--kubeconfig", kc]; CP, V = "t041-place-control-plane", "t041-place-worker3"; NS = "t-gw"
# name: (retries or None, connect timeout or None, leave out after n failures or None)
V4 = {"v-four": (4, "1s", None), "v-six": (6, "1s", None), "v-eight": (8, "1s", None), "v-six-half": (6, "500ms", None), "v-eight-half": (8, "500ms", None), "v-out": (3, "1s", 5)}
def run(*a, stdin=None):
    r = subprocess.run(a, input=stdin, capture_output=True, text=True)
    if r.returncode: raise SystemExit(r.stderr)
    return r.stdout
def say(s): print(s, flush=True); print(s, file=out, flush=True)
base = list(filter(None, (json.loads(x) for x in json.dumps(None).split("\n"))))
import re
items = [{"apiVersion": "v1", "kind": "Namespace", "metadata": {"name": NS}}]
for n, (tries, conn, leave) in V4.items():
    items += [
     {"apiVersion": "apps/v1", "kind": "Deployment", "metadata": {"name": n, "namespace": NS}, "spec": {"replicas": 2, "selector": {"matchLabels": {"a": n}}, "template": {"metadata": {"labels": {"a": n}}, "spec": {
        "nodeSelector": {"t006": "yes"}, "affinity": {"podAntiAffinity": {"requiredDuringSchedulingIgnoredDuringExecution": [{"topologyKey": "kubernetes.io/hostname", "labelSelector": {"matchLabels": {"a": n}}}]}},
        "containers": [{"name": "c", "image": "trial/steady:1", "imagePullPolicy": "Never", "env": [{"name": "NODE", "valueFrom": {"fieldRef": {"fieldPath": "spec.nodeName"}}}], "readinessProbe": {"tcpSocket": {"port": 8080}, "periodSeconds": 2}}]}}}},
     {"apiVersion": "v1", "kind": "Service", "metadata": {"name": n, "namespace": NS}, "spec": {"selector": {"a": n}, "ports": [{"port": 80, "targetPort": 8080}]}},
     {"apiVersion": "gateway.networking.k8s.io/v1", "kind": "HTTPRoute", "metadata": {"name": n, "namespace": NS}, "spec": {"hostnames": [n + ".localhost"], "parentRefs": [{"name": "serendip-external", "namespace": "kgateway-system"}], "rules": [{"backendRefs": [{"name": n, "port": 80}]}]}}]
    if tries: items.append({"apiVersion": "gateway.kgateway.dev/v1alpha1", "kind": "TrafficPolicy", "metadata": {"name": n, "namespace": NS}, "spec": {"targetRefs": [{"group": "gateway.networking.k8s.io", "kind": "HTTPRoute", "name": n}], "retry": {"attempts": tries, "retryOn": ["connect-failure"]}}})
    spec = {"targetRefs": [{"group": "", "kind": "Service", "name": n}]}
    if conn: spec["connectTimeout"] = conn; spec["circuitBreakers"] = {"maxRetries": 1024}
    if leave == "least": spec["loadBalancer"] = {"leastRequest": {}}; leave = None
    if leave: spec["outlierDetection"] = {"consecutive5xx": leave, "interval": "1s", "baseEjectionTime": "30s", "maxEjectionPercent": 50}
    if len(spec) > 1: items.append({"apiVersion": "gateway.kgateway.dev/v1alpha1", "kind": "BackendConfigPolicy", "metadata": {"name": n, "namespace": NS}, "spec": spec})
run(*K, "apply", "-f", "-", stdin=json.dumps({"apiVersion": "v1", "kind": "List", "items": items}))
for n in V4: run(*K, "rollout", "status", "-n", NS, "deploy/" + n, "--timeout=60s")
gw = json.loads(run(*K, "get", "pods", "-n", "kgateway-system", "-l", "app.kubernetes.io/name=serendip-external", "-o", "json"))["items"]
if [p["spec"]["nodeName"] for p in gw if "deletionTimestamp" not in p["metadata"]] != [CP]: raise SystemExit("the gateway isn't on the control-plane machine")
end = time.monotonic() + 45
for n in V4:
    while " 0 failed" not in (got := run("docker", "exec", "-e", "DIAL=127.0.0.1:31480", CP, "/steady", "call", "http://%s.localhost:31480/" % n, "500ms")):
        if time.monotonic() > end: raise SystemExit(n + " doesn't answer: " + got)
res = {}
def call(n): res[n] = run("docker", "exec", "-e", "DIAL=127.0.0.1:31480", CP, "/steady", "call", "http://%s.localhost:31480/" % n, "%ds" % (down + 10))
ts = [threading.Thread(target=call, args=(n,)) for n in V4]
[t.start() for t in ts]; time.sleep(5)
rules = [["INPUT", "-i"], ["OUTPUT", "-o"], ["FORWARD", "-i"], ["FORWARD", "-o"]]
for c, s in rules: run("docker", "exec", V, "iptables", "-I", c, s, "eth0", "-j", "DROP")
say("cut off 5 s after the callers began")
time.sleep(down)
for c, s in rules: run("docker", "exec", V, "iptables", "-D", c, s, "eth0", "-j", "DROP")
[t.join() for t in ts]
for n in V4: say("%s %s: %s" % (n, V4[n], "\n".join(res[n].splitlines()[:2])))
