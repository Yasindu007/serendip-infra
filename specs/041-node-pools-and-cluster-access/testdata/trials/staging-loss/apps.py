"""apps.py: three apps on staging, for a machine that's cut off. `fast` and `slow` have one copy, `fast` with recovery: fast; `two` gets its copies by the default."""
import json, subprocess, sys, time
K = ["sudo", "k3s", "kubectl"]
def run(*a, **k):
    r = subprocess.run(a, capture_output=True, text=True, **k)
    if r.returncode: sys.exit("%s -> %s" % (" ".join(a[:5]), (r.stderr or r.stdout)[-500:]))
    return r.stdout
def s(*a, doc=None): return json.loads(run("serendip", *a, *(["--resource", "-"] if doc else []), input=json.dumps(doc) if doc else None))
def have(kind, name, owner):
    got = run("serendip", kind, "list", *(["--ownerId", owner[-1][1]] if owner else []))
    ids = [l.split()[0] for l in got.splitlines()[1:] if l.split()[1:2] == [name]]
    return s(kind, "get", ids[0]) if ids else None
def new(kind, name, owner, spec):
    was = have(kind, name, owner)   # run again after a stop
    return was["metadata"]["id"] if was else s(kind, "create", doc={"metadata": {"name": name, "ownerRefs": [{"kind": k, "id": i} for k, i in owner]}, "spec": spec})["metadata"]["id"]
cut, nodes = sys.argv[1], [n["metadata"]["name"] for n in json.loads(run(*K, "get", "nodes", "-o", "json"))["items"]]
others = [n for n in nodes if not n.startswith((cut, "stage-1"))]
f = {"project": new("projects", "t006-check", [], {})}
f["environment"] = new("environments", "live", [("Project", f["project"])], {"production": True})
f["application"] = new("applications", "t006", [("Project", f["project"])], {})
def app(name, spec, d):
    c = new("components", name, [("Application", f["application"])], {"image": "trial/steady:1", "env": {"START": "4s"}, "ports": [{"name": "http", "port": 8080, "expose": True}], **spec})
    got = have("deployments", name, [("Environment", f["environment"])]) or s("deployments", "create", doc={"metadata": {"name": name, "ownerRefs": [{"kind": "Environment", "id": f["environment"]}]}, "spec": {"component": c, **d}})
    f[name] = {"component": c, "id": got["metadata"]["id"], "config": got["spec"].get("overrides")}
def settled(name):
    for _ in range(60):
        st = s("deployments", "get", f[name]["id"])["status"]
        if st.get("endpoints") and any(c["type"] == "Ready" and c["status"] == "True" for c in st.get("conditions", [])): f[name]["url"] = st["endpoints"][0]["url"]; return
        time.sleep(2)
    sys.exit(name + " isn't deployed: " + json.dumps(st)[:900])
one = {"overrides": {"config": {"replicas": 1}}}
run(*K, "cordon", *others)
try:
    app("fast", {"recovery": "fast"}, one); app("slow", {}, one); settled("fast"); settled("slow")
    run(*K, "uncordon", others[0]); app("two", {}, {}); settled("two")
finally: run(*K, "uncordon", *others)
json.dump(f, open("/home/ubuntu/t006.json", "w")); print(json.dumps(f, indent=1))
print(run(*K, "get", "pods", "-A", "-l", "openchoreo.dev/component", "--no-headers", "-o", "custom-columns=N:.metadata.name,ON:.spec.nodeName,P:.status.phase,T:.spec.tolerations[*].tolerationSeconds"))
