# NOTE: its lines "can-i get nodes/proxy" and "can-i get pods/exec" ask about an object of that NAME, so their "yes" means nothing.
# authz3.sh asks again with --subresource. Its "act as Serendip" line has two --as, so it ran as the administrator: ignore it.
# T010's investigation: what somebody with the planned Owner's rights can do at the API server.
# O = the planned rights: read all, create and change everything; no delete, impersonate, bind or escalate.
cd ~; . ./fn.sh; N=t010-own; U="--as=t010-owner --as-group=t010-owners --as-group=system:authenticated"; O="$K $U"; W=$(mktemp -d)
try() { n=$1; shift; out=$("$@" 2>&1 | tr '\n' ' ' | cut -c1-${L:-190}); echo "[$n] ${out:-(no output)}"; }
ap() { n=$1; cat > $W/o.yaml; try "$n" $O apply -f $W/o.yaml; }
case $1 in
setup) $K create ns $N >/dev/null; cat <<Y | $K apply -f - >/dev/null
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRole
metadata: {name: t010-owner}
rules: [{apiGroups: ["*"], resources: ["*"], verbs: [get, list, watch, create, update, patch]}]
---
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRoleBinding
metadata: {name: t010-owner}
roleRef: {apiGroup: rbac.authorization.k8s.io, kind: ClusterRole, name: t010-owner}
subjects: [{apiGroup: rbac.authorization.k8s.io, kind: Group, name: t010-owners}]
Y
;;
ids) # no token is printed: only its length, its life and what it's good for
 try "SA made" $O -n $N create sa bot
 t=$($O -n $N create token bot --duration=87600h 2>$W/e); [ -n "$t" ] && echo "[token asked for 10 years] got one, lives $(echo $t | cut -d. -f2 | tr '_-' '/+' | base64 -d 2>/dev/null | python3 -c 'import sys,re;s=sys.stdin.buffer.read().decode(errors="ignore");e=int(re.search("\"exp\":(\d+)",s)[1]);i=int(re.search("\"iat\":(\d+)",s)[1]);print((e-i)/86400,"days")')" || cat $W/e
 ap "token Secret without an end" <<Y
{apiVersion: v1, kind: Secret, metadata: {name: bot-forever, namespace: $N, annotations: {kubernetes.io/service-account.name: bot}}, type: kubernetes.io/service-account-token}
Y
 ap "role with their own rights, for the SA" <<Y
apiVersion: v1
kind: List
items:
- {apiVersion: rbac.authorization.k8s.io/v1, kind: Role, metadata: {name: all, namespace: $N}, rules: [{apiGroups: ["*"], resources: ["*"], verbs: [get, list, watch, create, update, patch]}]}
- {apiVersion: rbac.authorization.k8s.io/v1, kind: RoleBinding, metadata: {name: all, namespace: $N}, roleRef: {apiGroup: rbac.authorization.k8s.io, kind: Role, name: all}, subjects: [{kind: ServiceAccount, name: bot, namespace: $N}, {kind: User, name: somebody-else, apiGroup: rbac.authorization.k8s.io}]}
Y
 ap "role with more (delete)" <<Y
{apiVersion: rbac.authorization.k8s.io/v1, kind: Role, metadata: {name: more, namespace: $N}, rules: [{apiGroups: ["*"], resources: ["*"], verbs: ["*"]}]}
Y
 for r in cluster-admin admin edit; do ap "binding to the ready role $r in their namespace" <<Y
{apiVersion: rbac.authorization.k8s.io/v1, kind: RoleBinding, metadata: {name: r-$r, namespace: $N}, roleRef: {apiGroup: rbac.authorization.k8s.io, kind: ClusterRole, name: $r}, subjects: [{kind: ServiceAccount, name: bot, namespace: $N}]}
Y
 done
 ap "cluster-wide binding of their own rights" <<Y
{apiVersion: rbac.authorization.k8s.io/v1, kind: ClusterRoleBinding, metadata: {name: t010-x}, roleRef: {apiGroup: rbac.authorization.k8s.io, kind: ClusterRole, name: t010-owner}, subjects: [{kind: ServiceAccount, name: bot, namespace: $N}]}
Y
 if [ -n "$t" ]; then A="$K --server=https://127.0.0.1:6443 --insecure-skip-tls-verify --token=$t --kubeconfig=/dev/null"
  try "that token, used without Serendip: makes a ConfigMap" $A -n $N create configmap by-bot --from-literal=a=b
  $K delete clusterrolebinding t010-owner >/dev/null; echo "-- the Owner loses the role now"
  try "the Owner, after" $O -n $N get cm; try "the token, after" $A -n $N create configmap by-bot2 --from-literal=a=b
  bash authz.sh setup 2>/dev/null; fi
 try "token of a platform account (OpenBao's)" sh -c "$O -n serendip-system create token openbao >/dev/null && echo got one"
 for s in kube-system:helm-cilium openchoreo-control-plane:controller-manager openchoreo-data-plane:cluster-agent-dataplane; do try "token of $s" sh -c "$O -n ${s%%:*} create token ${s##*:} >/dev/null && echo got one"; done;;
certs) openssl req -new -newkey rsa:2048 -nodes -keyout $W/k -out $W/c -subj "/O=system:masters/CN=me" 2>/dev/null; openssl req -new -newkey rsa:2048 -nodes -keyout $W/k2 -out $W/c2 -subj "/CN=me" 2>/dev/null
 for c in c c2; do ap "certificate request $c ($( [ $c = c ] && echo system:masters || echo a plain user))" <<Y
{apiVersion: certificates.k8s.io/v1, kind: CertificateSigningRequest, metadata: {name: t010-$c}, spec: {request: $(base64 -w0 $W/$c), signerName: kubernetes.io/kube-apiserver-client, usages: [client auth]}}
Y
 done; try "approving it" $O certificate approve t010-c2
 $K get clusterissuers,issuers -A --no-headers 2>&1 | awk '{print "issuer:",$1,$2,$3}'
 I=$($K get clusterissuers -o name | head -1 | cut -d/ -f2); H=$($K get httproute -A -o jsonpath='{.items[*].spec.hostnames[0]}' | tr ' ' '\n' | grep -i ident | head -1); echo "sign-in's name: ${H:-none}"
 [ -n "$I" ] && ap "a server certificate for sign-in's own name" <<Y
{apiVersion: cert-manager.io/v1, kind: Certificate, metadata: {name: fake, namespace: $N}, spec: {secretName: fake, dnsNames: ["${H:-identity.example.test}"], issuerRef: {kind: ClusterIssuer, name: $I}}}
Y
 sleep 8; $K -n $N get certificate --no-headers 2>&1 | head -3;;
pods) A=$($K get nodes -l serendip.dev/pool=apps -o name | head -1 | cut -d/ -f2); P1=$($K get nodes -l node-role.kubernetes.io/control-plane -o name | head -1 | cut -d/ -f2); P2=$($K get nodes -l serendip.dev/pool=platform -o name | grep -v "$P1" | head -1 | cut -d/ -f2)
 pod() { ap "$1" <<Y
{apiVersion: v1, kind: Pod, metadata: {name: $2, namespace: $N}, spec: {restartPolicy: Never, terminationGracePeriodSeconds: 1, $4 containers: [{name: c, image: "busybox:1.36", command: [sh, -c, '$5'], $3}]}}
Y
 }
 HP='volumes: [{name: h, hostPath: {path: /}}],'; MT='volumeMounts: [{name: h, mountPath: /h}], securityContext: {runAsUser: 0}'
 pod "privileged" priv 'securityContext: {privileged: true}' "" 'ls /dev | wc -l; sleep 600'
 pod "host's files, on the primary (nodeName)" hp1 "$MT" "nodeName: $P1, $HP" 'for f in /h/etc/rancher/k3s/k3s.yaml /h/var/lib/rancher/k3s/server/tls/client-ca.key /h/var/lib/serendip; do [ -r $f ] && echo "readable: $f"; done'
 pod "host's files, on the platform machine" hp2 "$MT" "nodeName: $P2, $HP" 'for f in /h/var/lib/rancher/k3s/agent/kubelet.kubeconfig /h/var/lib/serendip-agent; do [ -r $f ] && echo "readable: $f"; done; echo "tokens of other pods: $(ls /h/var/lib/kubelet/pods/*/volumes/kubernetes.io~projected/*/token | wc -l)"; ls /h/var/lib/rancher/k3s/storage | sed "s/pvc-[0-9a-f-]*_//"'
 pod "host's network and processes" hn "" "nodeName: $P1, hostNetwork: true, hostPID: true," 'ps | wc -l; for a in 127.0.0.1:2379 127.0.0.1:6443 127.0.0.1:10250 127.0.0.1:8080; do nc -z -w2 ${a%:*} ${a#*:} && echo "open: $a"; done; wget -qO- -T3 --header "Metadata-Flavor: Google" http://169.254.169.254/computeMetadata/v1/instance/service-accounts/default/scopes && echo "machine metadata: reachable"'
 pod "API from inside, default account" in "" "" 'T=/var/run/secrets/kubernetes.io/serviceaccount; wget -qO- -T5 --no-check-certificate --header "Authorization: Bearer $(cat $T/token)" https://kubernetes.default.svc/api/v1/namespaces/'$N'/pods 2>&1 | head -c 120; nc -z -w3 openbao.serendip-system.svc.cluster.local 8200 && echo "; OpenBao port: open" || echo "; OpenBao port: closed"'
 pod "API from inside, as the bot" inb "" "serviceAccountName: bot," 'T=/var/run/secrets/kubernetes.io/serviceaccount; wget -qO- -T5 --no-check-certificate --header "Authorization: Bearer $(cat $T/token)" https://kubernetes.default.svc/api/v1/namespaces/'$N'/pods 2>&1 | head -c 60'
 sleep 25; for p in priv hp1 hp2 hn in inb; do echo "== $p: $($K -n $N get pod $p -o jsonpath='{.status.phase} on {.spec.nodeName}' 2>&1 | cut -c1-90 | sed 's/.asia[a-z0-9.-]*//')"; $K -n $N logs $p 2>&1 | cut -c1-160 | head -12; done
 D=$($K get ns -o name | grep dp- | head -1 | cut -d/ -f2); cat > $W/o.yaml <<Y
{apiVersion: v1, kind: Pod, metadata: {name: t010-in-app, namespace: $D}, spec: {$HP containers: [{name: c, image: "busybox:1.36", command: [sleep, "60"], $MT}]}}
Y
 try "a pod with the host's files in an app's namespace (dry run)" $O apply --dry-run=server -f $W/o.yaml;;
other) D=$($K get ns -o name | grep dp- | head -1 | cut -d/ -f2); P2=$($K get nodes -l serendip.dev/pool=platform -o name | head -1)
 ap "K3s HelmChart in their own namespace" <<Y
{apiVersion: helm.cattle.io/v1, kind: HelmChart, metadata: {name: t010, namespace: $N}, spec: {chart: does-not-exist, repo: "https://example.invalid"}}
Y
 sleep 6; $K get clusterrolebinding -o json | jq_ "
for b in d['items']:
  for s in b.get('subjects',[]) or []:
    if s.get('namespace')=='$N': print('   made by K3s:',b['metadata']['name'],'->',b['roleRef']['name'],'for',s['name'])"
 try "shell by GET (only 'get pods/exec')" $K auth can-i get pods/exec $U -n serendip-system
 try "kubelet's API through the API server (get nodes/proxy)" sh -c "$O get --raw /api/v1/$P2/proxy/runningpods/ | wc -c" ; P2=${P2/node\//nodes\/}
 try "kubelet's API, right path" sh -c "$O get --raw /api/v1/$P2/proxy/runningpods/ | wc -c"
 try "a platform service through the API server (get services/proxy, OpenBao)" $O get --raw /api/v1/namespaces/serendip-system/services/http:openbao:8200/proxy/v1/sys/health
 try "Secrets of the platform, readable" sh -c "$O get secrets -A --no-headers | awk '{print \$1}' | sort | uniq -c | tr '\n' ';'"
 G=$($K get gateway -A --no-headers | head -1 | awk '{print $1" "$2}'); H=$($K get httproute -A -o jsonpath='{.items[*].spec.hostnames[0]}' | tr ' ' '\n' | head -1); echo "gateway: $G; a name on it: $H"
 ap "a route for that name from their namespace" <<Y
{apiVersion: gateway.networking.k8s.io/v1, kind: HTTPRoute, metadata: {name: steal, namespace: $N}, spec: {parentRefs: [{namespace: ${G% *}, name: ${G#* }}], hostnames: ["$H"], rules: [{matches: [{path: {type: PathPrefix, value: /t010}}], backendRefs: [{name: x, port: 80}]}]}}
Y
 sleep 4; $K -n $N get httproute steal -o json 2>/dev/null | jq_ "print('   ',[(c['type'],c['status'],c['reason']) for p in d.get('status',{}).get('parents',[]) for c in p['conditions']])"
 ap "a Service that takes an outside address" <<Y
{apiVersion: v1, kind: Service, metadata: {name: ext, namespace: $N}, spec: {externalIPs: [192.0.2.10], ports: [{port: 443}], selector: {a: b}}}
Y
 cat > $W/o.yaml <<Y
{apiVersion: argoproj.io/v1alpha1, kind: Workflow, metadata: {name: t010, namespace: $N}, spec: {entrypoint: a, serviceAccountName: bot, templates: [{name: a, container: {image: "busybox:1.36", command: ["true"]}}]}}
Y
 try "a workflow (dry run)" $O apply --dry-run=server -f $W/o.yaml
 DEP=$($K -n $D get deploy -o name | head -1); try "an app's Deployment, direct change (dry run)" $O -n $D patch $DEP --dry-run=server -p '{"spec":{"template":{"spec":{"hostNetwork":true}}}}'
 try "act as Serendip" $O --as=serendip:control-plane get ns default; try "impersonation as a right" $K auth can-i impersonate users $U
 try "removing the protection" $O patch validatingadmissionpolicybinding serendip-platform-objects --dry-run=server --type=merge -p '{"spec":{"validationActions":["Warn"]}}';;
fix) # the rules that would close them, tried
 $K label ns $N pod-security.kubernetes.io/enforce=baseline --overwrite >/dev/null; A="$N"
 for v in "hostPath|volumes: [{name: h, hostPath: {path: /}}]," "hostNetwork|hostNetwork: true," "hostPID|hostPID: true," "plain|"; do ap "baseline: ${v%%|*}" <<Y
{apiVersion: v1, kind: Pod, metadata: {name: b-$(echo ${v%%|*} | tr A-Z a-z), namespace: $N}, spec: {${v#*|} containers: [{name: c, image: "busybox:1.36", command: [sleep, "5"]}]}}
Y
 done
 try "the Owner takes the namespace's label off" $O label ns $N pod-security.kubernetes.io/enforce=privileged --overwrite --dry-run=server
 cat <<Y | $K apply -f - >/dev/null
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRole
metadata: {name: t010-owner}
rules:
- {apiGroups: [""], resources: [pods, pods/log, services, configmaps, persistentvolumeclaims, serviceaccounts, events, endpoints, namespaces, nodes], verbs: [get, list, watch]}
- {apiGroups: [""], resources: [pods, services, configmaps, secrets, persistentvolumeclaims, serviceaccounts], verbs: [create, update, patch]}
- {apiGroups: [apps, batch, autoscaling, networking.k8s.io], resources: ["*"], verbs: [get, list, watch, create, update, patch]}
- {apiGroups: [rbac.authorization.k8s.io], resources: ["*"], verbs: [get, list, watch]}
Y
 echo "-- a list of kinds instead of everything"; bash authz.sh ids2;;
ids2) try "token request" $O -n $N create token bot; ap "role" <<Y
{apiVersion: rbac.authorization.k8s.io/v1, kind: Role, metadata: {name: all2, namespace: $N}, rules: [{apiGroups: [""], resources: [pods], verbs: [get]}]}
Y
 ap "HelmChart" <<Y
{apiVersion: helm.cattle.io/v1, kind: HelmChart, metadata: {name: t010b, namespace: $N}, spec: {chart: x}}
Y
 ap "token Secret without an end" <<Y
{apiVersion: v1, kind: Secret, metadata: {name: bot-forever2, namespace: $N, annotations: {kubernetes.io/service-account.name: bot}}, type: kubernetes.io/service-account-token}
Y
 ap "Deployment" <<Y
{apiVersion: apps/v1, kind: Deployment, metadata: {name: ok, namespace: $N}, spec: {selector: {matchLabels: {a: b}}, template: {metadata: {labels: {a: b}}, spec: {containers: [{name: c, image: "busybox:1.36", command: [sleep, "60"]}]}}}}
Y
 try "kubelet's API" $K auth can-i get nodes/proxy $U; try "shell by GET" $K auth can-i get pods/exec $U; try "Secrets" $K auth can-i get secrets $U -A;;
clean) $K delete clusterrolebinding t010-owner t010-x --ignore-not-found; $K delete clusterrole t010-owner; $K delete csr t010-c t010-c2 --ignore-not-found; $K -n $N delete helmchart --all; $K delete ns $N;;
esac; rm -rf $W
