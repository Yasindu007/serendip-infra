import json,sys,collections
d=json.load(sys.stdin); pol=collections.Counter(); routes=0; cl=collections.Counter(); other=set()
def walk(o,path=()):
    global routes
    if isinstance(o,dict):
        for k,v in o.items():
            if k=="retry_policy": pol[json.dumps(v,sort_keys=True)]+=1
            if k in("hedge_policy","per_try_timeout","request_mirror_policies","retry_policy_typed_config","internal_redirect_policy"): other.add(k)
            if k=="routes" and isinstance(v,list): routes+=len(v)
            walk(v)
    elif isinstance(o,list):
        for v in o: walk(v)
walk(d)
for c in d["configs"]:
    for x in c.get("dynamic_active_clusters",[]):
        x=x["cluster"]; cl[(x.get("connect_timeout"),json.dumps(x.get("circuit_breakers",{}).get("thresholds",[{}])[0].get("max_retries")),bool(x.get("outlier_detection")))]+=1
print("retry policies:",dict(pol)); print("routes:",routes,"; other ways to send again:",sorted(other) or "none"); print("clusters (connect timeout, parallel retries, leaves copies out):",dict(cl))
