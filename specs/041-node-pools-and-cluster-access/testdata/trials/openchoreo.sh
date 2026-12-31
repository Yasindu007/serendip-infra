#!/usr/bin/env bash
# Going back after borrowing, for an app OpenChoreo deployed, called through the gateway at 20 a second.
# openchoreo.sh back [times] | state
cd "$(dirname "$0")"; . ./lib.sh
ns=$(k get ns -o name | sed -n 's,namespace/\(dp-openchoreo.*\),\1,p'); d=$(k get deploy -n $ns -o jsonpath='{.items[0].metadata.name}')
state() {
	k get deploy $d -n $ns -o jsonpath='{"generation "}{.metadata.generation}{", replicas "}{.spec.replicas}{"\nready check "}{.spec.template.spec.containers[0].readinessProbe}{"\nstop "}{.spec.template.spec.containers[0].lifecycle}{"\nspread "}{.spec.template.spec.topologySpreadConstraints}{"\nrestarted "}{.spec.template.metadata.annotations.kubectl\.kubernetes\.io/restartedAt}{"\n"}'
	echo "namespace pool: $(k get ns $ns -o jsonpath='{.metadata.labels.trial/pool}')"
	k get pods -n $ns -o custom-columns=NODE:.spec.nodeName,P:.status.phase --no-headers | sort | uniq -c
}
back() {
	host=$(k get httproute -n $ns -o jsonpath='{.items[0].spec.hostnames[0]}'); path=$(k get httproute -n $ns -o jsonpath='{.items[0].spec.rules[0].matches[0].path.value}')
	ip=$(docker inspect -f '{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}' k3d-t041-agent-2)
	docker exec k3d-t041-server-0 sh -c "grep -q $host /etc/hosts || echo '$ip $host' >> /etc/hosts"
	# Its own machine is off, so the platform machine lends.
	k label node k3d-t041-agent-0 trial/serves-apps=yes --overwrite >/dev/null; k cordon k3d-t041-agent-1 >/dev/null; k delete pods -n $ns --all --force --grace-period=0 >/dev/null 2>&1; sleep 1; k wait --for=condition=Ready pod --all -n $ns --timeout=50s >/dev/null
	echo "borrowed: $(k get pods -n $ns -o jsonpath='{.items[*].spec.nodeName}')"
	# It's well again: the lending ends first, so the new copy has one place to go. The old one isn't moved by that.
	k uncordon k3d-t041-agent-1 >/dev/null; k label node k3d-t041-agent-0 trial/serves-apps- >/dev/null
	docker exec k3d-t041-server-0 /steady call http://$host:31480$path ${1:-36s} & sleep 6; echo "restart asked 6 s after the calls began; ready then: $(k get deploy $d -n $ns -o jsonpath='{.status.readyReplicas}')"
	k rollout restart deploy/$d -n $ns >/dev/null; wait
	echo "back: $(k get pods -n $ns --field-selector=status.phase=Running -o jsonpath='{.items[*].spec.nodeName}')"
}
call() { docker exec k3d-t041-server-0 /steady call http://$(k get httproute -n $ns -o jsonpath='{.items[0].spec.hostnames[0]}'):31480$(k get httproute -n $ns -o jsonpath='{.items[0].spec.rules[0].matches[0].path.value}') $1; }
# The new copy has nowhere to run: the old one must go on.
stuck() {
	k cordon k3d-t041-agent-1 >/dev/null; call 20s & sleep 2; k rollout restart deploy/$d -n $ns >/dev/null; wait
	k get pods -n $ns -o custom-columns=NODE:.spec.nodeName,P:.status.phase --no-headers; k uncordon k3d-t041-agent-1 >/dev/null; k rollout status deploy/$d -n $ns --timeout=40s | tail -1
}
# Two copies on two apps machines: either is drained, then one is lost at once.
two() {
	k label node k3d-t041-agent-0 trial/pool=apps trial/serves-apps=yes --overwrite >/dev/null
	k get pods -n $ns -o custom-columns=NODE:.spec.nodeName,P:.status.phase --no-headers | sort | uniq -c
	for n in agent-0 agent-1; do
		call 20s & sleep 3; k drain k3d-t041-$n --ignore-daemonsets --delete-emptydir-data --pod-selector=openchoreo.dev/component --timeout=30s 2>&1 | tail -1; wait; k uncordon k3d-t041-$n >/dev/null
		k rollout restart deploy/$d -n $ns >/dev/null; k rollout status deploy/$d -n $ns --timeout=60s >/dev/null
	done
}
lost() { call ${1:-55s} & sleep 4; docker kill k3d-t041-agent-1 >/dev/null; wait; docker start k3d-t041-agent-1 >/dev/null; }
"$@"
