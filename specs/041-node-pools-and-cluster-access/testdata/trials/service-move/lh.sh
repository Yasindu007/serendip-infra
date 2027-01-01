# lh.sh up|pod: the replicated storage package, and a volume on a machine of a named pool
cd ~; . ./fn.sh
case $1 in
up) ./s provider-instances create --resource '{"metadata":{"name":"replicatedstorage"},"spec":{"capabilityId":"replicatedstorage","providerId":"replicatedstorage"}}' | grep -m1 '"id"'
  for i in $(seq 25); do P=$(plans | awk '$2=="prepareReplicatedStorage"&&/Proposed/{print $1;exit}'); [ -n "$P" ] && break; sleep 3; done; ./s plan apply $P 2>&1 | grep -v '^ \|^{\|^}' ; echo "plan $P";;
st) plans | grep prepareRep; ./s provider-instances list --json | jq_ "
for p in d.get('items',d) if isinstance(d,dict) else d: print(p['metadata']['name'],[(c['status'],c['message'][:250]) for c in p['status'].get('conditions',[]) if c['type']=='Ready'])"; $K -n longhorn-system get pods -o wide --no-headers 2>/dev/null | awk '{print $1,$2,$3,$7}' | sed 's/.asia[a-z0-9.-]*//'; $K -n longhorn-system get settings.longhorn.io taint-toleration -o json | jq_ "print('taint-toleration', d['value'], d.get('status'))"; $K get nodes -o json | jq_ "
for n in d['items']: print(n['metadata']['name'][:6],n['spec'].get('taints'))";;
pod) N=$($K get nodes -o name | grep t009-2 | cut -d/ -f2); SC=$($K get sc -o name | grep -i "longhorn\|replicated" | head -1 | cut -d/ -f2); echo "class $SC"
cat <<Y | $K apply -f - >/dev/null
apiVersion: v1
kind: Namespace
metadata: {name: lhtest}
---
apiVersion: v1
kind: PersistentVolumeClaim
metadata: {name: d, namespace: lhtest}
spec: {accessModes: [ReadWriteOnce], storageClassName: $SC, resources: {requests: {storage: 1Gi}}}
---
apiVersion: v1
kind: Pod
metadata: {name: w$2, namespace: lhtest}
spec:
  tolerations: [{operator: Exists, effect: NoSchedule}]
  nodeSelector: {kubernetes.io/hostname: ${2:+$($K get nodes -o name | grep t009-$2 | cut -d/ -f2)}}
  terminationGracePeriodSeconds: 1
  containers: [{name: c, image: "busybox:1.36", command: [sh, -c, "cat /d/f; date >> /d/f; sync; sleep 1d"], volumeMounts: [{name: d, mountPath: /d}]}]
  volumes: [{name: d, persistentVolumeClaim: {claimName: d}}]
Y
t=$SECONDS; $K -n lhtest wait --for=condition=Ready pod/w$2 --timeout=90s; echo "$((SECONDS-t)) s"; $K -n lhtest exec w$2 -- cat /d/f; $K -n longhorn-system get volumes.longhorn.io,replicas.longhorn.io -o json | jq_ "
for v in d['items']: print(v['kind'],v['spec'].get('nodeID','')[:6],v['status'].get('state') or v['status'].get('currentState'),v['status'].get('robustness'))";;
esac
