#!/usr/bin/env bash
# Going back after borrowing, at 20 requests a second for each app. Under a minute.
# Each app starts on the lender; its own machine is well again; it's restarted there with one copy more and none fewer.
# An app here takes 4 s to start, 200 ms to answer, and dies at once when told to stop.
# return.sh "<name> <readiness yes|no> <wait before stopping, s> <copies> [never: the new copy never starts]" ...
cd "$(dirname "$0")"; . ./lib.sh
make() {
name=$1 ready=$2 pre=$3 copies=$4
probe=""; [ $ready = no ] || probe="readinessProbe: {tcpSocket: {port: 8080}, periodSeconds: 2},"
stop=""; [ $pre = 0 ] || stop="lifecycle: {preStop: {sleep: {seconds: $pre}}},"
k apply -f - >/dev/null <<YAML
apiVersion: apps/v1
kind: Deployment
metadata: {name: $name, namespace: t-apps, labels: {trial: return}}
spec:
  replicas: $copies
  strategy: {rollingUpdate: {maxSurge: 1, maxUnavailable: 0}}
  selector: {matchLabels: {a: $name}}
  template:
    metadata: {labels: {a: $name}}
    spec:
      containers: [{name: c, image: trial/steady:1, imagePullPolicy: Never, $probe $stop
        env: [{name: START, value: 4s}, {name: NODE, valueFrom: {fieldRef: {fieldPath: spec.nodeName}}}]}]
---
apiVersion: v1
kind: Service
metadata: {name: $name, namespace: t-apps, labels: {trial: return}}
spec: {selector: {a: $name}, ports: [{port: 80, targetPort: 8080}]}
YAML
}
restart() { if [ -z "$2" ]; then k rollout restart deploy/$1 -n t-apps; else k set env deploy/$1 -n t-apps START=1h; fi >/dev/null; }
k cordon k3d-t041-agent-1 >/dev/null
for c in "$@"; do make $c & done; wait
for c in "$@"; do set -- $c; k rollout status deploy/$1 -n t-apps --timeout=40s >/dev/null; done
exec 3>&1
sleep 5; k uncordon k3d-t041-agent-1 >/dev/null
for a in $(k get deploy -n t-apps -l trial=return -o jsonpath='{.items[*].metadata.name}'); do
	ip=$(k get svc $a -n t-apps -o jsonpath='{.spec.clusterIP}')
	(docker exec k3d-t041-server-0 /steady call http://$ip/ 28s | sed "s/^/$a: /") &
done
sleep 4
for a in $(k get deploy -n t-apps -l trial=return -o jsonpath='{.items[*].metadata.name}'); do case $a in never*) restart $a never ;; *) restart $a "" ;; esac & done
wait
k delete deploy,svc -n t-apps -l trial=return --force --grace-period=0 >/dev/null 2>&1
