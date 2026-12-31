# Trials of T001. kubectl runs inside the throwaway cluster's server, so nothing else on this PC is touched.
export MSYS_NO_PATHCONV=1
k() { docker exec -i k3d-t041-server-0 kubectl "$@"; }
show() { k get pods -A -l 'a in (many,named,waits,service)' -o custom-columns=A:.metadata.labels.a,NODE:.spec.nodeName,P:.status.phase --no-headers | sort | uniq -c; }
off() { docker stop -t 2 k3d-t041-$1 >/dev/null; k taint node k3d-t041-$1 node.kubernetes.io/out-of-service=x:NoExecute >/dev/null; }
on() { docker start k3d-t041-$1 >/dev/null; k wait --for=condition=Ready node/k3d-t041-$1 --timeout=60s >/dev/null; k taint node k3d-t041-$1 node.kubernetes.io/out-of-service- >/dev/null; }
