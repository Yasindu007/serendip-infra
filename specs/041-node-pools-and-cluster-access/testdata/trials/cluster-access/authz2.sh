cd ~; . ./fn.sh; N=t010-own; U="--as=t010-owner --as-group=t010-owners --as-group=system:authenticated"; O="$K $U"
P1=$($K get nodes -l node-role.kubernetes.io/control-plane -o name | head -1 | cut -d/ -f2); P2=$($K get nodes -l serendip.dev/pool=platform -o name | grep -v "$P1" | head -1 | cut -d/ -f2); D=$($K get ns -o name | grep dp- | head -1 | cut -d/ -f2)
cat <<Y | $O apply -f - 
apiVersion: v1
kind: List
items:
- {apiVersion: v1, kind: Pod, metadata: {name: in2, namespace: $N}, spec: {restartPolicy: Never, serviceAccountName: bot, containers: [{name: c, image: "curlimages/curl:8.10.1", command: [sh, -c, 'T=\$(cat /var/run/secrets/kubernetes.io/serviceaccount/token); for p in namespaces/$N/pods namespaces/serendip-system/secrets; do curl -sk -m5 -o /dev/null -w "\$p %{http_code}\n" -H "Authorization: Bearer \$T" https://kubernetes.default.svc/api/v1/\$p; done; curl -sk -m5 -o /dev/null -w "no credential %{http_code}\n" https://kubernetes.default.svc/api/v1/namespaces; curl -s -m4 -o /dev/null -w "OpenBao %{http_code}\n" http://openbao.serendip-system:8200/v1/sys/health']}]}}
- {apiVersion: v1, kind: Pod, metadata: {name: tok, namespace: $N}, spec: {restartPolicy: Never, nodeName: $P2, volumes: [{name: h, hostPath: {path: /}}], containers: [{name: c, image: "busybox:1.36", securityContext: {privileged: true}, command: [sh, -c, 'n=0; for f in /h/var/lib/kubelet/pods/*/volumes/kubernetes.io~projected/*/token; do [ -s \$f ] && cat \$f >/dev/null && n=\$((n+1)); done; echo "tokens of other pods readable: \$n"; ls /h/var/lib/rancher/k3s/storage | sed "s/pvc-[0-9a-f-]*_//"'], volumeMounts: [{name: h, mountPath: /h}]}]}}
Y
echo "-- ADR 0035's rules against the same rights:"
$O -n $D get releasebindings.openchoreo.dev >/dev/null 2>&1; R=$($K get releasebindings.openchoreo.dev -A --no-headers | head -1 | awk '{print $1" "$2}'); $O -n ${R% *} label releasebindings.openchoreo.dev ${R#* } t010=x --dry-run=server 2>&1 | cut -c1-260
echo "-- would the apps' namespaces pass Kubernetes' own pod rules?"; for l in baseline restricted; do echo "$l:"; $K label ns $D pod-security.kubernetes.io/enforce=$l --dry-run=server --overwrite 2>&1 | cut -c1-260; done
echo "-- builds:"; $K label ns $($K get ns -o name | grep workflows- | head -1 | cut -d/ -f2) pod-security.kubernetes.io/enforce=baseline --dry-run=server 2>&1 | cut -c1-260
sleep 22; for p in in2 tok; do echo "== $p"; $K -n $N logs $p 2>&1 | head -14; done
echo "-- shell by GET, for a role that only reads:"; $K create clusterrole t010-r --verb=get,list,watch --resource='*.*' >/dev/null; $K create clusterrolebinding t010-r --clusterrole=t010-r --user=t010-reader >/dev/null
$K --as=t010-reader -n $N exec b-x -- true 2>&1 | head -1; $K --as=t010-reader -n $N exec priv -- sh -c 'echo ran as $(id -u)' 2>&1 | head -2 | cut -c1-200; $K delete clusterrole/t010-r clusterrolebinding/t010-r >/dev/null
bash authz.sh fix
