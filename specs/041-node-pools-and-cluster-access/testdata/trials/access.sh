#!/usr/bin/env bash
# kubectl through the proxy: reading, changing, refusals, a shell, a port-forward, watches, and blocking somebody. Under a minute.
# access.sh <folder with the throwaway cluster's k.yaml> <proxy binary>
cd "$(dirname "$0")"; . ./lib.sh; F=$1
O="kubectl --kubeconfig $F/owner.yaml" R="kubectl --kubeconfig $F/reader.yaml"
k apply -f - >/dev/null <<'YAML'
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRoleBinding
metadata: {name: trial-owner}
roleRef: {apiGroup: rbac.authorization.k8s.io, kind: ClusterRole, name: cluster-admin}
subjects: [{apiGroup: rbac.authorization.k8s.io, kind: Group, name: "trial:owner"}]
---
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRoleBinding
metadata: {name: trial-reader}
roleRef: {apiGroup: rbac.authorization.k8s.io, kind: ClusterRole, name: view}
subjects: [{apiGroup: rbac.authorization.k8s.io, kind: Group, name: "trial:reader"}]
YAML
k create ns t-access >/dev/null 2>&1; k run web -n t-access --image=nginxinc/nginx-unprivileged:1.29-alpine --image-pull-policy=Never >/dev/null 2>&1
k wait --for=condition=Ready pod/web -n t-access --timeout=30s >/dev/null
"$2" $F/k.yaml 127.0.0.1:18643 5s 2> $F/proxy.log & px=$!; trap 'kill $px $w 2>/dev/null' EXIT; sleep 2
stats() { curl -s http://127.0.0.1:18645/trial/stats; }
echo "== the owner reads: $($O get pods -n t-access --no-headers | wc -l) pod; who am I: $($O auth whoami -o jsonpath='{.status.userInfo.username}')"
echo "== the reader: $($R get pods -n t-access --no-headers | wc -l) pod; secrets: $($R get secrets -n t-access 2>&1 | cut -c1-120)"
echo "== the reader changes: $($R label pod web -n t-access a=b 2>&1 | cut -c1-140)"
echo "== the owner changes: $($O label pod web -n t-access a=b 2>&1)"
echo "== the owner as somebody else: $($O --as=root get pods 2>&1 | tail -1 | cut -c1-140)"
echo "== a command: $($O exec -n t-access web -- sh -c 'echo out; echo err >&2; exit 3' 2>&1 | tr '\n' '|')"
echo "== input through a shell: $(echo 'echo $((6*7))' | $O exec -i -n t-access web -- sh)"
$O exec -n t-access web -- sh -c 'head -c 20000000 /dev/zero > /tmp/big' ; at=$(date +%s%N)
echo "== 20 MB out of a command: $($O exec -n t-access web -- cat /tmp/big | wc -c) bytes in $((($(date +%s%N)-at)/1000000)) ms"
$O port-forward -n t-access web 18644:8080 >/dev/null 2>$F/pf.log & w=$!; sleep 3
echo "== a port-forward: $(for i in $(seq 20); do curl -s -m 5 -o /dev/null -w '%{http_code}\n' http://127.0.0.1:18644/; done | sort | uniq -c)"; kill $w
echo "== before watches: $(stats)"
curl -s -X POST 'http://127.0.0.1:18645/trial/watch?n=50'; sleep 4
echo "== 50 open watches: $(stats)"
$O get pods -n t-access -w > $F/watch.log 2>&1 & w=$!
$O exec -n t-access web -- sleep 60 > $F/shell.log 2>&1 & s=$!; sleep 3; at=$(date +%s%N)
curl -s -X POST 'http://127.0.0.1:18645/trial/block?who=owner'
wait $s; echo "== blocked: the shell ended after $((($(date +%s%N)-at)/1000000)) ms: $(tail -1 $F/shell.log | cut -c1-120)"
sleep 3; echo "== after it: $(stats)"; echo "== the watch: $(tail -1 $F/watch.log | cut -c1-120), running: $(kill -0 $w 2>/dev/null && echo yes || echo no)"; echo "== the next command: $($O get pods 2>&1 | tail -1 | cut -c1-140)"
sed -E 's/.*(owner|reader) /\1 /' $F/proxy.log | grep -E "websocket|SPDY" | sort | uniq -c
k delete ns t-access --wait=false >/dev/null
