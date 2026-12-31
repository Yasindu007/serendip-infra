# return.sh cordon SECONDS: borrow by cordon, go back under load
. ~/.profile; K="sudo k3s kubectl"; N=01a2c46f-d099-74b9-b7a3-5ef33872118e
D=$(python3 -c 'import json;print(json.load(open("/home/ubuntu/t005.json"))["deployment"])')
NS=$($K get deploy -A --no-headers | awk '$2 ~ /^steady-/{print $1" "$2}'); set -- "$@" $NS; DP=$4; NS=$3
where() { $K get pods -n $NS -l openchoreo.dev/component --no-headers -o wide | awk '$1 ~ /^steady/{print $1,$2,$3,substr($(NF-2),1,7)}' | tr '\n' ';'; }
URL=$(serendip deployments get $D | python3 -c 'import json,sys;print(json.load(sys.stdin)["status"]["endpoints"][0]["url"])'); echo "$URL"
echo "start: $(where)"
serendip node cordon $N >/dev/null || exit 1
for i in $(seq 40); do $K get node -l serendip.dev/pool=platform,serendip.dev/serves-apps=yes --no-headers 2>/dev/null | grep -q . && break; sleep 2; done; echo "lent after $((i*2)) s"
$K rollout restart deploy/$DP -n $NS >/dev/null; $K rollout status deploy/$DP -n $NS --timeout=60s | tail -1; echo "borrowed: $(where)"
/tmp/steady call $URL ${2}s > /tmp/call-app.txt 2>&1 &
sleep 5; serendip node uncordon $N >/dev/null; t=$(date +%s)
for i in $(seq 60); do sleep 1; w=$(where); case "$w" in *stage-2*) ;; *stage-3*) echo "back after $(( $(date +%s)-t )) s: $w"; break ;; esac; done
wait; echo "$(where)"; cat /tmp/call-app.txt
serendip deployments get $D | python3 -c 'import json,sys;d=json.load(sys.stdin)["status"];print([(c["type"],c["status"],c["reason"]) for c in d["conditions"]])'
