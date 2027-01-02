"""T010 on a real install, as a person who signed in. No secret value is printed."""
import glob
from base import *
def kc(a): return json.loads(subprocess.run("sudo k3s kubectl %s -o json" % a, shell=True, capture_output=True, text=True).stdout)
bad = 0
def check(what, ok, detail=""):
    global bad; bad += not ok; print("PASS" if ok else "FAIL", what, "" if ok else str(detail)[:400])
pods = [p for p in kc("get pods -A")["items"] if p["metadata"]["namespace"].startswith("dp-")]
ns = pods[0]["metadata"]["namespace"]
check("every namespace outside the platform's has the baseline rules", api("GET", "/v1/platform/protection")["status"]["conditions"][-1]["status"] == "True", api("GET", "/v1/platform/protection")["status"]["conditions"][-1])
lab = kc("get ns " + ns)["metadata"]["labels"]; check("the apps' namespace does", lab.get("pod-security.kubernetes.io/enforce") == "baseline", lab)
check("apps run there: a secret, a secret file, an identity and a volume; one built from source", len(pods) >= 2 and all(p["status"]["phase"] == "Running" for p in pods), [(p["metadata"]["name"], p["status"]["phase"]) for p in pods])
full = next(p for p in pods if any("persistentVolumeClaim" in v for v in p["spec"]["volumes"]))
n = subprocess.run("sudo k3s kubectl exec -n %s %s -- sh -c 'test -n \"$WORD\" && test \"$(cat /etc/app/word)\" = \"$WORD\" && echo 010 > /data/f && cat /data/f'" % (ns, full["metadata"]["name"]), shell=True, capture_output=True, text=True)
check("the app reads its secret and its secret file, and writes its volume", n.stdout.strip() == "010", n.stderr)
events = kc("get events -A")["items"]
v = [e["message"][:200] for e in events if "violates PodSecurity" in e.get("message", "")]
check("nothing of Serendip's was refused by the pod rules", not v, v)
vol = items(api("GET", "/v1/volumes"))[0]["metadata"]["id"]
def backup(how):
    r = cli("backup", "run", vol, "--vault", facts["vault"], "--consistency", how, "--json"); b = json.loads(r.stdout)["metadata"]["id"]
    p = until("backup", lambda: (lambda o: o if o["status"].get("settled") else None)(api("GET", "/v1/recoverypoints/" + b)), 300)
    check("a backup of the volume (%s)" % how, p["status"]["phase"] == "Succeeded", p["status"]); return b
b = backup("stop")
subprocess.run("sudo k3s kubectl exec -n %s deploy/%s -- sh -c 'echo changed > /data/f'" % (ns, "x"), shell=True, capture_output=True)
r = cli("volumes", "restore", vol, "--recoveryPoint", b, "--reason", "t010")
def restored():
    s = api("GET", "/v1/volumes/" + vol)["status"].get("restore") or {}; return s.get("phase") in ("Succeeded", "Failed") and s
s = until("restore", restored, 400); check("a restore over the volume", s["phase"] == "Succeeded", s)
# As the person.
tok = admin(); C = API + "/v1/cluster"
def k(m, p, body=None, ct="application/json", token=None):
    return http(m, C + p, None if body is None else json.dumps(body).encode(), token or tok, headers={"Content-Type": ct})[:2]
why = lambda d: d.get("message", "") if isinstance(d, dict) else str(d)
dep = next(d for d in kc("get deploy -n " + ns)["items"] if d["spec"]["template"]["spec"]["containers"][0]["image"].startswith("nginx")); name = dep["metadata"]["name"]; D = "/apis/apps/v1/namespaces/%s/deployments" % ns
st, d = k("GET", D); check("the Owner lists the apps", st == 200 and len(d["items"]) >= 2, d)
sm = "application/strategic-merge-patch+json"
def no(what, text, *a, **kw):
    st, d = k(*a, **kw); check("refused: " + what, st in (403, 422) and text in why(d), (st, why(d)))
def yes(what, *a, **kw):
    st, d = k(*a, **kw); check("done: " + what, st in (200, 201), (st, why(d)))
no("a Secret", "Secrets", "GET", "/api/v1/namespaces/%s/secrets" % ns); no("zero by patch", "Approval", "PATCH", D + "/" + name, {"spec": {"replicas": 0}}, sm)
no("zero by scale", "Approval", "PATCH", D + "/" + name + "/scale", {"spec": {"replicas": 0}}, "application/merge-patch+json"); no("delete", "Approval", "DELETE", D + "/" + name)
no("the platform's namespace", "the platform's own", "POST", "/api/v1/namespaces/openchoreo-control-plane/configmaps", {"metadata": {"name": "x"}})
no("a token", "no tokens", "POST", "/api/v1/namespaces/%s/serviceaccounts/default/token" % ns, {}); no("a chart", "chart", "POST", "/apis/helm.cattle.io/v1/namespaces/default/helmcharts", {"metadata": {"name": "x"}})
own = [(kind, o["metadata"]["name"]) for kind in ("services", "configmaps", "networkpolicies.networking.k8s.io") for o in kc("get %s -n %s" % (kind, ns))["items"] if o["metadata"]["name"] != "kube-root-ca.crt"]; print("beside the apps:", sorted({x[0] for x in own}), len(own))
for kind, o in own:
    base = "/apis/networking.k8s.io/v1" if kind.startswith("network") else "/api/v1"
    no("changing what Serendip made beside an app (%s)" % kind.split(".")[0], "Serendip", "PATCH", "%s/namespaces/%s/%s/%s" % (base, ns, kind.split(".")[0], o), {"metadata": {"annotations": {"x": "y"}}}, sm)
sec = next((s["metadata"]["name"] for s in kc("get secrets -n " + ns)["items"]), None)
pod = lambda spec: {"metadata": {"name": "t010-x"}, "spec": dict({"containers": [{"name": "c", "image": "nginx:1.27-alpine"}]}, **spec)}
P = "/api/v1/namespaces/%s/pods" % ns
if sec: no("a pod with an app's Secret", "Secret", "POST", P, pod({"volumes": [{"name": "s", "secret": {"secretName": sec}}]}))
sa = full["spec"]["serviceAccountName"]; no("a pod with the app's identity", "", "POST", P, pod({"serviceAccountName": sa})); no("a pod with the machine's files", "", "POST", P, pod({"volumes": [{"name": "h", "hostPath": {"path": "/"}}]}))
yes("a restart", "PATCH", D + "/" + name, {"spec": {"template": {"metadata": {"annotations": {"kubectl.kubernetes.io/restartedAt": "2027-01-02T00:00:00Z"}}}}}, sm)
yes("a ConfigMap of their own", "POST", "/api/v1/namespaces/%s/configmaps" % ns, {"metadata": {"name": "t010"}, "data": {"word": "not-to-be-logged"}})
until("the app is back", lambda: (lambda s: s.get("updatedReplicas") == s.get("readyReplicas") == s.get("replicas") == 1)(kc("get deploy %s -n %s" % (name, ns))["status"]), 120); check("the app is back after the restart", True)
st, d, _ = http("GET", C + D, None, KEY); check("an API key that is Owner gets nothing", st == 403, st)
acts = json.dumps(api("GET", "/v1/activity?kind=ClusterObject&limit=200"))
check("Activity has the restart and the refusals, without a value", "kubectl.verb" in acts and "not-to-be-logged" not in acts, "")
# An assistant's fast recovery can't be tried here without an assistant's sign-in.
print("bad:", bad)
