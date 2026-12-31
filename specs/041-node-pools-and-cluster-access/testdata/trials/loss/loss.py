"""T005's study: how long an app is away when its machine suddenly dies, and where that time goes.

loss.py <kubeconfig> kill|cut <seconds down> <out>

On the throwaway kind cluster t041-place. The apps start on worker3 and may go to the others. Their images are on every
machine, so no pull is in the numbers. kill stops the machine at once, as a power cut does; cut leaves it running with no
network. Every time is this computer's, counted from the failure. The callers run on the control-plane machine and use
the apps' Services, not the gateway.
"""
import json, subprocess, sys, threading, time

kubeconfig, mode, down, out = sys.argv[1], sys.argv[2], int(sys.argv[3]), open(sys.argv[4], "w", encoding="utf-8")
CP, VICTIM, OTHER, NS = "t041-place-control-plane", "t041-place-worker3", "t041-place-worker2", "t-loss"
K = ["kubectl", "--kubeconfig", kubeconfig]
# name: (copies, seconds the pod stays on a machine that's gone; None is the cluster's 300, a volume)
APPS = {"one-300": (1, None, False), "one-60": (1, 60, False), "one-30": (1, 30, False), "one-0": (1, 0, False),
        "two-300": (2, None, False), "two-30": (2, 30, False), "files": (1, 30, True)}
t0 = None
lock = threading.Lock()


def say(text):
    at = "     -  " if t0 is None else "%6.1f s" % (time.monotonic() - t0)
    with lock:
        print(at, text, flush=True)
        print(at, text, file=out, flush=True)


def run(*a, stdin=None):
    return subprocess.run(a, input=stdin, capture_output=True, text=True, check=True).stdout


def manifest(copies_wanted):
    items = [{"apiVersion": "v1", "kind": "Namespace", "metadata": {"name": NS}}]
    for name, (copies, stay, files) in APPS.items():
        if copies != copies_wanted:
            continue
        pod = {"terminationGracePeriodSeconds": 10,
               "containers": [{"name": "c", "image": "trial/steady:1", "imagePullPolicy": "Never",
                               "env": [{"name": "START", "value": "4s"}, {"name": "NODE", "valueFrom": {"fieldRef": {"fieldPath": "spec.nodeName"}}}],
                               "readinessProbe": {"tcpSocket": {"port": 8080}, "periodSeconds": 2}}],
               "affinity": {"podAntiAffinity": {"preferredDuringSchedulingIgnoredDuringExecution": [{"weight": 100, "podAffinityTerm":
                       {"topologyKey": "kubernetes.io/hostname", "labelSelector": {"matchLabels": {"a": name}}}}]}}}
        if stay is not None:
            pod["tolerations"] = [{"key": "node.kubernetes.io/" + k, "operator": "Exists", "effect": "NoExecute", "tolerationSeconds": stay}
                                  for k in ("unreachable", "not-ready")]
        strategy = {"rollingUpdate": {"maxSurge": 1, "maxUnavailable": 0}}
        if files:
            strategy = {"type": "Recreate"}
            pod["volumes"] = [{"name": "d", "persistentVolumeClaim": {"claimName": name}}]
            pod["containers"][0]["volumeMounts"] = [{"name": "d", "mountPath": "/data"}]
            items.append({"apiVersion": "v1", "kind": "PersistentVolumeClaim", "metadata": {"name": name, "namespace": NS},
                          "spec": {"accessModes": ["ReadWriteOnce"], "resources": {"requests": {"storage": "10Mi"}}}})
        items += [{"apiVersion": "apps/v1", "kind": "Deployment", "metadata": {"name": name, "namespace": NS},
                   "spec": {"replicas": copies, "strategy": strategy, "selector": {"matchLabels": {"a": name}},
                            "template": {"metadata": {"labels": {"a": name}}, "spec": pod}}},
                  {"apiVersion": "v1", "kind": "Service", "metadata": {"name": name, "namespace": NS},
                   "spec": {"selector": {"a": name}, "ports": [{"port": 80, "targetPort": 8080}]}}]
    return json.dumps({"apiVersion": "v1", "kind": "List", "items": items})


def watch(path, facts):
    """Says each fact about an object when it first holds or changes."""
    seen = {}
    p = subprocess.Popen(K + ["get", "--raw", path], stdout=subprocess.PIPE, text=True)
    watchers.append(p)
    for line in p.stdout:
        e = json.loads(line)
        if e["type"] == "BOOKMARK" or "metadata" not in e["object"]:
            continue
        for what, value in facts(e["type"], e["object"]).items():
            if seen.get(what) != value:
                seen[what] = value
                if t0 is not None:
                    say("%s %s" % (what, value))


def node(kind, o):
    if o["metadata"]["name"] != VICTIM:
        return {}
    ready = next(c["status"] for c in o["status"]["conditions"] if c["type"] == "Ready")
    taints = sorted(t["key"].split("/")[-1] + ":" + t["effect"] for t in o["spec"].get("taints", []) if t["key"].startswith("node.kubernetes.io/"))
    return {"MACHINE Ready": ready, "MACHINE taints": ",".join(taints) or "none"}


def pod(kind, o):
    name, on = o["metadata"]["labels"]["a"] + " " + o["metadata"]["name"][-5:], o["spec"].get("nodeName", "")
    ready = next((c["status"] for c in o["status"].get("conditions", []) if c["type"] == "Ready"), "False")
    state = "gone" if kind == "DELETED" else ("told to stop, " if "deletionTimestamp" in o["metadata"] else "") + ("ready" if ready == "True" else "not ready")
    return {"%s on %s:" % (name, on or "no machine"): state}


def call(name, ip, seconds):
    text = run("docker", "exec", CP, "/steady", "call", "http://%s/" % ip, "%ds" % seconds)
    results.append((name, text.strip().replace(CP[:10], "").replace("\n", " ")))


watchers, results = [], []
# Both machines take apps, so nothing has to be borrowed.
run(*K, "label", "node", VICTIM, "serendip.dev/serves-apps=yes", "serendip.dev/keeps-apps=yes", "--overwrite")
run(*K, "uncordon", VICTIM)
# The single copies start while the other machine is closed, so all are on the one that fails.
run(*K, "cordon", OTHER)
for copies in (1, 2):
    run(*K, "apply", "-f", "-", stdin=manifest(copies))
    for name in APPS:
        if APPS[name][0] == copies:
            run(*K, "rollout", "status", "deploy/" + name, "-n", NS, "--timeout=90s")
    run(*K, "uncordon", OTHER)
time.sleep(5)
where = run(*K, "get", "pods", "-n", NS, "-o", "jsonpath={range .items[*]}{.metadata.labels.a}={.spec.nodeName} {end}")
say("before: " + where)
threads = [threading.Thread(target=watch, args=a, daemon=True) for a in (("/api/v1/nodes?watch=1", node), ("/api/v1/namespaces/%s/pods?watch=1" % NS, pod))]
total = down + 75
ips = {a: run(*K, "get", "svc", a, "-n", NS, "-o", "jsonpath={.spec.clusterIP}") for a in APPS}
callers = [threading.Thread(target=call, args=(a, ip, total)) for a, ip in ips.items()]
for t in threads:
    t.start()
time.sleep(3)
begun = time.monotonic()
for t in callers:
    t.start()
time.sleep(5)
t0 = time.monotonic()
rules = [["INPUT", "-i"], ["OUTPUT", "-o"], ["FORWARD", "-i"], ["FORWARD", "-o"]]
if mode == "kill":
    run("docker", "kill", VICTIM)
else:
    for chain, side in rules:
        run("docker", "exec", VICTIM, "iptables", "-I", chain, side, "eth0", "-j", "DROP")
say("the machine is %s (the callers began %.1f s before)" % ({"kill": "dead", "cut": "cut off"}[mode], t0 - begun))
while time.monotonic() - t0 < down:
    time.sleep(1)
if mode == "cut":
    ps = run("docker", "exec", VICTIM, "crictl", "ps", "-o", "json")
    say("still running on it: " + " ".join(sorted(c["labels"]["io.kubernetes.pod.name"].rsplit("-", 2)[0] for c in json.loads(ps)["containers"]
                                                    if c["labels"]["io.kubernetes.pod.namespace"] == NS)))
    for chain, side in rules:
        run("docker", "exec", VICTIM, "iptables", "-D", chain, side, "eth0", "-j", "DROP")
else:
    run("docker", "start", VICTIM)
say("the machine is back")
for t in callers:
    t.join()
for p in watchers:
    p.terminate()
say("callers, in seconds from their start:")
for name, text in sorted(results):
    say("  %s: %s" % (name, text))
run(*K, "cordon", VICTIM)
run(*K, "label", "node", VICTIM, "serendip.dev/serves-apps-", "serendip.dev/keeps-apps-")
run(*K, "delete", "ns", NS, "--wait=true", "--timeout=60s")
