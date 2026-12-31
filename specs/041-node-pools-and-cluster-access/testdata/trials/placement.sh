#!/usr/bin/env bash
# Placement: lending by a label, a machine that comes back, a broken policy, no policy. About a minute.
cd "$(dirname "$0")"; . ./lib.sh
k label node k3d-t041-agent-0 trial/serves-apps- >/dev/null 2>&1
off agent-1; k delete pods -A -l 'a in (many,waits)' --force --grace-period=0 >/dev/null 2>&1; sleep 8
echo "== apps machine off, nobody lends"; show
k label node k3d-t041-agent-0 trial/serves-apps=yes >/dev/null; sleep 8
echo "== the platform machine lends: pods that waited start, not made again"; show
on agent-1; sleep 3
echo "== apps machine back: nothing moves by itself"; show
k get mutatingadmissionpolicy serendip-placement -o json | sed 's/variables.pool), value: \\"yes\\"/variables.nothing), value: \\"yes\\"/' | k apply -f - 2>&1 | cut -c1-200
k get mutatingadmissionpolicy serendip-placement -o json | sed "s/namespaceObject.metadata.labels\['trial\/pool'\]/namespaceObject.metadata.labels['trial\/none']/" | k apply -f - >/dev/null 2>&1; sleep 3
k run broken -n t-apps --image=nginxinc/nginx-unprivileged:1.29-alpine --image-pull-policy=Never >/dev/null; k wait --for=condition=Ready pod/broken -n t-apps --timeout=20s
echo "== a policy that fails: selector '$(k get pod broken -n t-apps -o jsonpath='{.spec.nodeSelector}')'"
k delete mutatingadmissionpolicybinding serendip-placement >/dev/null; k delete mutatingadmissionpolicy serendip-placement >/dev/null; sleep 2
k run without -n t-apps --image=nginxinc/nginx-unprivileged:1.29-alpine --image-pull-policy=Never >/dev/null; k wait --for=condition=Ready pod/without -n t-apps --timeout=20s
k delete pod broken without -n t-apps --force --grace-period=0 >/dev/null 2>&1
k apply -f - < placement.yaml >/dev/null; sleep 3
k rollout restart deploy -n t-apps many >/dev/null; k rollout restart deploy -n t-wait waits >/dev/null; k rollout status deploy/many -n t-apps --timeout=40s | tail -1; sleep 3
echo "== the policy again, apps restarted"; show
