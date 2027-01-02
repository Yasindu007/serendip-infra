import json, re, secrets, sys
from base import *
def get(p): return api("GET", p)
def kc(a): return json.loads(subprocess.run("sudo k3s kubectl %s -o json" % a, shell=True, capture_output=True, text=True).stdout)
roles = {r["spec"]["roleName"]: r["metadata"]["id"] for r in items(get("/v1/authorization/roleDefinitions"))}
def assign(ptype, pid, role, scope, name): return api("POST", "/v1/authorization/roleAssignments", {"metadata": {"name": name}, "spec": {"principal": {"type": ptype, "id": pid}, "roleDefinitionId": roles[role], "scope": scope}})

a, k, build, files = facts["a"], facts["k"], facts["build"], facts["files"]
proj, env, app, sid, build = (facts[x] for x in ("project", "env", "app", "secret", "build"))
http80 = [{"name": "http", "port": 80}]
full = next(c["metadata"]["id"] for c in items(get("/v1/components")) if c["metadata"]["name"] == "full")
dep = create("/v1/deployments", "full", ("Environment", env), {"component": full, "identity": {"type": "SystemAssigned"}})
pid = until("identity", lambda: ((get("/v1/deployments/" + dep)["status"].get("identity") or {}).get("principalId")), 120)
assign("workload", pid, "Secrets User", {"kind": "Secret", "id": sid}, "full-word")
save(full=full, dep=dep)
until("full ready", lambda: cond(get("/v1/deployments/" + dep)).get("status") == "True", 400); print("app with secret, secret file, identity and volume: Ready")
until("builds ready", lambda: cond(get("/v1/provider-instances/" + build)).get("status") == "True", 900); print("builds ready")
src = create("/v1/components", "source", ("Application", app), {"image": "", "source": {"repository": "https://github.com/serendipinfra/serendip-t014-public"}, "ports": http80})
sdep = create("/v1/deployments", "source", ("Environment", env), {"component": src}); save(src=src, sdep=sdep)
until("source ready", lambda: cond(get("/v1/deployments/" + sdep)).get("status") == "True", 1500); print("app built from source: Ready")
