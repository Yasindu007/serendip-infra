"""T009 on real machines. seed | state NAME | probe SECONDS NAME | sum NAME... Values never leave the machine: only hashes are shown."""
import base64, hashlib, json, os, re, secrets, subprocess, sys, threading, time, urllib.parse, urllib.request, urllib.error
API, REG, ISS = "http://127.0.0.1:8088", "http://127.0.0.1:5000", "http://identity.localhost:30080"
KEY = subprocess.run(["sudo", "cat", "/var/lib/serendip/ops.key"], capture_output=True, text=True).stdout.strip()
F = "facts.json"; facts = json.load(open(F)) if os.path.exists(F) else {}
def save(**k): facts.update(k); os.umask(0o077); json.dump(facts, open(F, "w"))
class NR(urllib.request.HTTPRedirectHandler):
    def redirect_request(self, *a): return None
op = urllib.request.build_opener(NR)
def http(m, url, body=None, token=None, form=False, headers=None, t=20):
    h = dict(headers or {}); data = None
    if body is not None:
        data = body if isinstance(body, bytes) else (urllib.parse.urlencode(body) if form else json.dumps(body)).encode()
        h.setdefault("Content-Type", "application/x-www-form-urlencoded" if form else "application/json")
    if token: h["Authorization"] = "Bearer " + token
    try: r = op.open(urllib.request.Request(url, data=data, headers=h, method=m), timeout=t)
    except urllib.error.HTTPError as e: r = e
    raw = r.read()
    try: return r.status, json.loads(raw) if raw else {}, r.headers
    except ValueError: return r.status, raw, r.headers
def api(m, p, b=None):
    st, d, _ = http(m, API + p, b, KEY)
    if st // 100 != 2: raise SystemExit("%s %s: %s %s" % (m, p, st, str(d)[:400]))
    return d
def items(d): return d.get("items", []) if isinstance(d, dict) else d
def create(p, name, owner=None, spec=None):
    md = {"name": name}
    if owner: md["ownerRefs"] = [{"kind": owner[0], "id": owner[1]}]
    return api("POST", p, {"metadata": md, "spec": spec or {}})["metadata"]["id"]
def until(what, f, limit=100):
    end = time.time() + limit
    while time.time() < end:
        v = f()
        if v: return v
        time.sleep(2)
    raise SystemExit("never: " + what)
def cond(o, t="Ready"): return next((c for c in o["status"].get("conditions", []) if c["type"] == t), {})
def sha(b): return hashlib.sha256(b if isinstance(b, bytes) else json.dumps(b, sort_keys=True).encode()).hexdigest()[:12]
def secret(name, data):
    sid = create("/v1/secrets", name, None, {"path": "t010/" + name}); api("POST", "/v1/secrets/%s/value" % sid, {"data": data}); return sid
def cli(*a): return subprocess.run(["./s", *a], capture_output=True, text=True)
def sign_in(user, pw):
    v = secrets.token_urlsafe(48); ch = base64.urlsafe_b64encode(hashlib.sha256(v.encode()).digest()).rstrip(b"=").decode(); rd = "http://127.0.0.1:8250/callback"
    st, _, h = http("GET", ISS + "/oauth2/authorize?" + urllib.parse.urlencode({"response_type": "code", "client_id": "serendip", "redirect_uri": rd, "scope": "openid profile", "state": "s", "code_challenge": ch, "code_challenge_method": "S256"}))
    loc = urllib.parse.parse_qs(urllib.parse.urlparse(h.get("Location") or "").query); ex, auth = loc["executionId"][0], loc["authId"][0]
    _, step, _ = http("POST", ISS + "/flow/execute", {"executionId": ex})
    st, done, _ = http("POST", ISS + "/flow/execute", {"executionId": ex, "challengeToken": step.get("challengeToken"), "action": "action_001", "inputs": {"username": user, "login_hint": user, "password": pw}})
    if not isinstance(done, dict) or not done.get("assertion"): raise Exception("credentials not accepted %s" % st)
    _, cb, _ = http("POST", ISS + "/oauth2/auth/callback", {"assertion": done["assertion"], "authId": auth})
    code = urllib.parse.parse_qs(urllib.parse.urlparse(cb["redirect_uri"]).query)["code"][0]
    return http("POST", ISS + "/oauth2/token", {"grant_type": "authorization_code", "client_id": "serendip", "code": code, "redirect_uri": rd, "code_verifier": v}, form=True)[1]["access_token"]
def admin(): return sign_in("admin", open("pw").read().strip())
def seed():
    roles = {r["spec"]["roleName"]: r["metadata"]["id"] for r in items(api("GET", "/v1/authorization/roleDefinitions"))}
    api("POST", "/v1/authorization/roleAssignments", {"metadata": {"name": "ops-secrets"}, "spec": {"principal": {"type": "apiKey", "id": "ops"}, "roleDefinitionId": roles["Secrets Officer"], "scope": {}}})
    sids = {n: secret(n, {"word": secrets.token_hex(20)}) for n in ("greeting", "db-password", "api-token")}
    a, k = secret("vault-access", {"value": open("ga").read().strip()}), secret("vault-secret", {"value": open("gs").read().strip()})
    vault = create("/v1/backupvaults", "store", None, {"endpoint": "http://10.90.0.11:30900", "bucket": "backups", "prefix": "t010", "region": "garage", "accessKeySecretId": a, "secretKeySecretId": k})
    save(secrets=sids, vault=vault)
    pw = re.search(r"^  ((?:[A-Z2-7]{4}-){12}[A-Z2-7]{4})$", cli("backup", "vault", "create-key", vault).stdout, re.M).group(1)
    cli("backup", "vault", "confirm-key", vault, "--lastCharacters", pw[-9:])
    until("vault ready", lambda: cond(api("GET", "/v1/backupvaults/" + vault)).get("status") == "True")
    pol = {"spec": {"vault": vault, "schedule": {"frequency": "daily", "at": "03:00", "timeZone": "UTC"}, "keep": 7, "enabled": True}}
    st, d, _ = http("PUT", API + "/v1/platformbackup/policy", pol, KEY); print("policy", st, "" if st < 300 else d)
    proj = create("/v1/projects", "shop"); env = create("/v1/environments", "production", ("Project", proj)); app = create("/v1/applications", "store", ("Project", proj))
    comp = create("/v1/components", "web", ("Application", app), {"image": "hashicorp/http-echo:1.0", "args": ["-text=ok", "-listen=:8080"], "ports": [{"name": "http", "port": 8080}]})
    dep = create("/v1/deployments", "web", ("Environment", env), {"component": comp}); save(project=proj, dep=dep, comp=comp)
    blob = secrets.token_bytes(30 << 20); dg = "sha256:" + hashlib.sha256(blob).hexdigest(); cfg = b"{}"; cd = "sha256:" + hashlib.sha256(cfg).hexdigest()
    for b, d in ((blob, dg), (cfg, cd)):
        st, _, h = http("POST", REG + "/v2/t010/blobs/uploads/"); loc = h["Location"]; loc = loc if loc.startswith("http") else REG + loc
        st, _, _ = http("PUT", loc + ("&" if "?" in loc else "?") + "digest=" + d, b, headers={"Content-Type": "application/octet-stream"}, t=60); print("blob", st)
    man = json.dumps({"schemaVersion": 2, "mediaType": "application/vnd.oci.image.manifest.v1+json", "config": {"mediaType": "application/vnd.oci.image.config.v1+json", "digest": cd, "size": 2}, "layers": [{"mediaType": "application/vnd.oci.image.layer.v1.tar", "digest": dg, "size": len(blob)}]}).encode()
    print("manifest", http("PUT", REG + "/v2/t010/manifests/1", man, headers={"Content-Type": "application/vnd.oci.image.manifest.v1+json"})[0]); save(blob=dg); print("seeded")
def kit():
    r = cli("platform-backup", "kit", "create"); m = re.search(r"^check: (\S+)", r.stdout, re.M)
    r = cli("platform-backup", "kit", "confirm", "--help"); print(r.stdout[:600]) if not m else None
    flag = re.search(r"--(\w+) VALUE", r.stdout).group(1); r = cli("platform-backup", "kit", "confirm", "--" + flag, m.group(1)); print("kit confirm", r.returncode, r.stderr[:200])
def state(name):
    o = {}
    o["secrets"] = {n: sha(api("GET", "/v1/secrets/%s/value" % i)) for n, i in facts["secrets"].items()}
    tok = admin(); ppl = items(api("GET", "/v1/people")); o["people"] = [len(ppl), sha(sorted(str(p.get("id") or p["metadata"]["id"]) for p in ppl))]
    o["admin may"] = http("GET", API + "/v1/projects/" + facts["project"], token=tok)[0]
    if "token" not in facts: save(token=tok)
    o["earlier token"] = http("GET", API + "/v1/projects/" + facts["project"], token=facts["token"])[0]
    o["signing keys"] = sha(sorted(http("GET", ISS + "/oauth2/jwks")[1]["keys"], key=lambda x: x["kid"]))
    st, raw, _ = http("GET", REG + "/v2/t010/blobs/" + facts["blob"], t=60); o["image"] = [st, "sha256:" + hashlib.sha256(raw).hexdigest() == facts["blob"]]
    pods = json.loads(subprocess.run("sudo k3s kubectl get pods -A -o json", shell=True, capture_output=True, text=True).stdout)["items"]
    o["app pods"] = sorted([p["metadata"]["name"], p["spec"]["nodeName"][:6], sum(c["restartCount"] for c in p["status"]["containerStatuses"])] for p in pods if p["metadata"]["namespace"].startswith("dp-"))
    o["claims"] = subprocess.run("sudo k3s kubectl get pv -o json", shell=True, capture_output=True, text=True).stdout
    o["claims"] = sorted([(p["spec"].get("claimRef") or {}).get("name"), p["status"]["phase"], p["spec"]["persistentVolumeReclaimPolicy"], p["spec"]["nodeAffinity"]["required"]["nodeSelectorTerms"][0]["matchExpressions"][0]["values"][0][:6], ",".join(k.split("/")[1] for k in p["metadata"].get("labels", {}) if "serendip.dev" in k)] for p in json.loads(o["claims"])["items"])
    json.dump(o, open("state-%s.json" % name, "w")); [print(k, v) for k, v in o.items()]
def probe(secs, name):
    svc = json.loads(subprocess.run("sudo k3s kubectl get svc -A -o json", shell=True, capture_output=True, text=True).stdout)["items"]
    ip = lambda ns, n: next(s["spec"]["clusterIP"] for s in svc if s["metadata"]["namespace"] == ns and s["metadata"]["name"] == n)
    web = [s for s in svc if s["metadata"]["namespace"].startswith("dp-")][0]["spec"]; sid = facts["secrets"]["greeting"]
    ok = lambda url, **k: http("GET", url, t=2, **k)[0] in (200, 401, 403)
    P = {"web": lambda: http("GET", "http://%s:%d/" % (web["clusterIP"], web["ports"][0]["port"]), t=2)[0] == 200, "identity": lambda: http("GET", ISS + "/.well-known/openid-configuration", t=2)[0] == 200,
         "secrets": lambda: http("GET", API + "/v1/secrets/%s/value" % sid, token=KEY, t=3)[0] == 200, "images": lambda: http("GET", REG + "/v2/", t=2)[0] == 200, "serendip": lambda: http("GET", API + "/v1/projects", token=KEY, t=2)[0] == 200,
         "logs": lambda: ok("http://%s:5080/healthz" % ip("openchoreo-observability-plane", "openobserve")), "gateway": lambda: http("GET", "http://127.0.0.1:30080/", t=2)[0] > 0}
    stop = time.time() + secs
    def run(n, f):
        with open("p-%s-%s" % (name, n), "w") as o:
            while time.time() < stop and not os.path.exists("stop"):
                t = time.time()
                try: v = f()
                except Exception: v = False
                o.write("%.2f %d\n" % (t, v)); o.flush(); time.sleep(max(0, .5 - (time.time() - t)))
    ts = [threading.Thread(target=run, args=a) for a in P.items()]; [t.start() for t in ts]; [t.join() for t in ts]
def summ(name):
    import glob
    for f in sorted(glob.glob("p-%s-*" % name)):
        rows = [l.split() for l in open(f)]; gaps = []; s = None
        for t, v in rows:
            t = float(t)
            if v == "0" and s is None: s = t
            if v == "1" and s is not None: gaps.append((s, t - s)); s = None
        if s: gaps.append((s, -1))
        print("%-10s %5d looks; away: %s" % (f.split("-")[-1], len(rows), ", ".join("%s for %.1f s" % (time.strftime("%H:%M:%S", time.gmtime(a)), b) for a, b in gaps) or "never"))
if __name__ == "__main__": c, *a = sys.argv[1:]; {"seed": seed, "kit": kit, "state": state, "probe": lambda s, n: probe(int(s), n), "sum": summ}[c](*a)
